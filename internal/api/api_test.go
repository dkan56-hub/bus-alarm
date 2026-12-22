package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/postgres"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/testenv"
)

var env *testenv.Env

func TestMain(m *testing.M) { testenv.Main(m, &env) }

func TestReservationAPI(t *testing.T) {
	if env == nil {
		t.Skip("integration test (needs Docker)")
	}
	ctx := context.Background()
	store, err := postgres.Open(ctx, env.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	rdb := redis.Connect(env.RedisAddr, 5)
	defer rdb.Close()
	srv := httptest.NewServer((&Server{Store: store, RDB: rdb, Token: "secret"}).Handler())
	defer srv.Close()

	call := func(method, path, body, token string) (int, map[string]any) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("X-Internal-Token", token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	if code, _ := call("GET", "/healthz", "", ""); code != 200 {
		t.Fatalf("healthz = %d", code)
	}
	good := `{"chatId":42,"stopId":"ST100","routeNo":"146","weekdays":[1,2,3,4,5],"start":"07:00","end":"08:30","stopsBefore":3}`
	if code, _ := call("POST", "/internal/reservations", good, ""); code != 401 {
		t.Fatalf("no token = %d, want 401", code)
	}
	if code, _ := call("POST", "/internal/reservations", good, "wrong"); code != 401 {
		t.Fatalf("wrong token = %d, want 401", code)
	}
	for name, body := range map[string]string{
		"midnight crossing": strings.Replace(good, `"end":"08:30"`, `"end":"00:30"`, 1),
		"unknown route":     strings.Replace(good, `"146"`, `"999"`, 1),
		"unknown field":     strings.Replace(good, `{`, `{"x":1,`, 1),
	} {
		if code, out := call("POST", "/internal/reservations", body, "secret"); code != 400 {
			t.Errorf("%s = %d %v, want 400", name, code, out)
		}
	}
	code, created := call("POST", "/internal/reservations", good, "secret")
	if code != 201 || created["active"] != true || created["end"] != "08:30" {
		t.Fatalf("create = %d %v", code, created)
	}
	id := fmt.Sprint(created["id"])
	if code, got := call("GET", "/internal/reservations/"+id, "", "secret"); code != 200 || got["start"] != "07:00" {
		t.Fatalf("get = %d %v", code, got)
	}
	if code, _ := call("POST", "/internal/reservations/"+id+"/deactivate", "", "secret"); code != 204 {
		t.Fatalf("deactivate = %d", code)
	}
	if code, got := call("GET", "/internal/reservations/"+id, "", "secret"); code != 200 || got["active"] != false {
		t.Fatalf("after deactivate = %d %v", code, got)
	}
	if code, _ := call("GET", "/internal/reservations/99999", "", "secret"); code != 404 {
		t.Fatalf("missing = %d", code)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/internal/reservations?chatId=42", nil)
	req.Header.Set("X-Internal-Token", "secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil || len(list) != 1 {
		t.Fatalf("list = %v %v", list, err)
	}
}
