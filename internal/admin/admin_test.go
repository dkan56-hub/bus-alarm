package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/postgres"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
	"github.com/dkan56-hub/bus-alarm/internal/engine"
	"github.com/dkan56-hub/bus-alarm/internal/testenv"
)

var env *testenv.Env

func TestMain(m *testing.M) { testenv.Main(m, &env) }

type fixture struct {
	store *postgres.Store
	rdb   *redis.Client
	srv   *Server
	http  *httptest.Server
}

func setup(t *testing.T) *fixture {
	t.Helper()
	if env == nil {
		t.Skip("integration test (needs Docker)")
	}
	ctx := context.Background()
	store, err := postgres.Open(ctx, env.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if _, err := store.Pool.Exec(ctx, `TRUNCATE deliveries, reservations, users, admin_audit, load_test_runs RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	rdb := redis.Connect(env.RedisAddr, 10)
	t.Cleanup(func() { _ = rdb.Close() })
	if err := rdb.FlushAll(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	f := &fixture{store: store, rdb: rdb}
	f.srv = &Server{Store: store, RDB: rdb, Auth: &Auth{DevNoAuth: true}, DailyLimit: 1000, Env: "test"}
	f.http = httptest.NewServer(f.srv.Handler())
	t.Cleanup(f.http.Close)
	return f
}

// reserve는 하루 종일·매일 감시하는 예약을 만든다.
func (f *fixture) reserve(t *testing.T, chat int64, stop, route string) domain.Reservation {
	t.Helper()
	r, err := f.store.CreateReservation(context.Background(), domain.Reservation{
		ChatID: chat, StopID: stop, RouteNo: route, Weekdays: []time.Weekday{0, 1, 2, 3, 4, 5, 6},
		Start: 0, End: 24 * 60, StopsBefore: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (f *fixture) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := f.store.Pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// call은 관리 API를 부르고 JSON을 out에 푼다. 쓰기 요청에는 X-Admin-Request를 붙인다.
func (f *fixture) call(t *testing.T, method, path, body string, out any) int {
	t.Helper()
	req, _ := http.NewRequest(method, f.http.URL+path, strings.NewReader(body))
	if method != "GET" {
		req.Header.Set("X-Admin-Request", "1")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("%s %s: decode: %v", method, path, err)
		}
	}
	return resp.StatusCode
}

func TestDashboardNumbers(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	now := time.Now()
	today := domain.ServiceDate(now)

	a := f.reserve(t, 1001, "ST100", "146")
	f.reserve(t, 1001, "ST200", "146")
	f.reserve(t, 1002, "ST100", "360")
	f.reserve(t, 1003, "ST300", "402") // 오늘 쉬기: 활성이지만 감시하지 않는다
	off := f.reserve(t, 1004, "ST101", "146")
	if err := f.store.PauseOn(ctx, 1003, today); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetActive(ctx, off.ID, false); err != nil {
		t.Fatal(err)
	}

	// 최근 1시간 발송 5건(지연 1~4초, 10초) + 차단 1건 + 2시간 전 1건(지연 계산에서 빠진다).
	recent := now.Add(-10 * time.Minute)
	for i, ms := range []int{1000, 2000, 3000, 4000, 10000} {
		rec(t, f, postgres.Delivery{ReservationID: a.ID, Date: domain.ServiceDate(recent), VehicleID: fmt.Sprint("V", i),
			SentAt: recent, Delay: time.Duration(ms) * time.Millisecond, Result: "sent", Attempts: 1, RemainingStops: 2})
	}
	rec(t, f, postgres.Delivery{ReservationID: a.ID, Date: domain.ServiceDate(recent), VehicleID: "VB", SentAt: recent, Result: "blocked", Attempts: 1})
	old := now.Add(-2 * time.Hour)
	rec(t, f, postgres.Delivery{ReservationID: a.ID, Date: domain.ServiceDate(old), VehicleID: "VOLD", SentAt: old, Delay: 99 * time.Second, Result: "sent", Attempts: 2})

	f.rdb.Set(ctx, "quota:busapi:"+today, 612, time.Hour)
	f.rdb.Set(ctx, engine.NowCountKey(today), 12, time.Hour)
	f.rdb.XGroupCreateMkStream(ctx, engine.PollStream, engine.Group, "$")
	for range 3 {
		f.rdb.XAdd(ctx, &redis.XAddArgs{Stream: engine.PollStream, Values: map[string]any{"job": "{}"}})
	}
	for i := range 2 {
		f.rdb.XAdd(ctx, &redis.XAddArgs{Stream: engine.DLQStream, Values: map[string]any{"chatId": fmt.Sprint(1001 + i), "error": "x"}})
	}
	f.rdb.ZAdd(ctx, engine.EnginesKey,
		redis.Z{Score: float64(now.Unix()), Member: "engine-1"},
		redis.Z{Score: float64(now.Unix() - 1), Member: "engine-2"},
		redis.Z{Score: float64(now.Unix() - 120), Member: "engine-gone"})
	f.rdb.Set(ctx, "lock:schedule:"+now.UTC().Format("200601021504"), "engine-2", time.Minute)
	f.rdb.Set(ctx, engine.StatKey(engine.StatCacheHit, now), 7, time.Hour)
	f.rdb.Set(ctx, engine.StatKey(engine.StatCacheHit, now.Add(-30*time.Minute)), 3, time.Hour)
	f.rdb.Set(ctx, engine.StatKey(engine.StatCacheHit, now.Add(-90*time.Minute)), 100, time.Hour) // 1시간 밖
	f.rdb.Set(ctx, engine.StatKey(engine.StatBusCall, now.Add(-5*time.Minute)), 4, time.Hour)
	f.rdb.Set(ctx, engine.StatKey(engine.StatBusError, now.Add(-59*time.Minute)), 1, time.Hour)

	var d Dashboard
	if code := f.call(t, "GET", "/admin/api/dashboard", "", &d); code != 200 {
		t.Fatalf("dashboard = %d", code)
	}
	check := func(name string, got, want any) {
		t.Helper()
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	check("active", d.Reservations.Active, 4)
	check("users", d.Reservations.Users, 3)
	check("pausedToday", d.Reservations.PausedToday, 1)
	check("watching reservations", d.Watching.Reservations, 3)
	check("watching stops", d.Watching.Stops, 2)
	check("delay count", d.Delay.Count, 5)
	check("p50", d.Delay.P50Ms, 3000)
	check("p95", d.Delay.P95Ms, 8800) // 4000 + 0.8 × (10000 − 4000)
	check("busapi used", d.BusAPI.Used, 612)
	check("busapi limit", d.BusAPI.Limit, 1000)
	check("now", d.BusAPI.Now, 12)
	check("poll waiting", d.Engine.PollWaiting, 3)
	check("send waiting", d.Engine.SendWaiting, 0)
	check("dlq", d.Engine.DLQ, 2)
	check("instances", d.Engine.Instances, []string{"engine-2", "engine-1"})
	check("scheduler", d.Engine.Scheduler, "engine-2")
	check("cache hits", d.Engine.CacheHits, 10)
	check("bus calls", d.Engine.BusCalls, 4)
	check("bus errors", d.Engine.BusErrors, 1)
	if domain.ServiceDate(recent) == today {
		check("hourly at recent", d.Hourly[recent.In(domain.Seoul).Hour()], 5) // 차단 1건은 세지 않는다
	}

	var list []Delivery
	if code := f.call(t, "GET", "/admin/api/deliveries?limit=10", "", &list); code != 200 || len(list) != 7 {
		t.Fatalf("deliveries = %d, %d rows", code, len(list))
	}
	if last := list[len(list)-1]; last.VehicleID != "VOLD" || last.Attempts != 2 || *last.DelayMs != 99000 {
		t.Errorf("oldest delivery = %+v", last)
	}
	for _, it := range list {
		if it.Result == "blocked" && it.DelayMs != nil {
			t.Errorf("blocked delivery has delay %v", *it.DelayMs)
		}
	}
}

func rec(t *testing.T, f *fixture, d postgres.Delivery) {
	t.Helper()
	if err := f.store.RecordDelivery(context.Background(), d); err != nil {
		t.Fatal(err)
	}
}

func TestReservationsListAndToggle(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	a := f.reserve(t, 9990004821, "ST100", "146")
	b := f.reserve(t, 1172, "ST200", "402")
	f.rdb.Set(ctx, "daily:"+fmt.Sprint(a.ID)+":"+domain.ServiceDate(time.Now()), 2, time.Hour)

	type page struct {
		Items []Reservation `json:"items"`
		Total int           `json:"total"`
	}
	var p page
	if code := f.call(t, "GET", "/admin/api/reservations", "", &p); code != 200 || p.Total != 2 {
		t.Fatalf("list = %d %+v", code, p)
	}
	got := p.Items[1] // 최신순: b, a
	if got.ID != a.ID || got.ChatTail != "4821" || got.StopName != "강남역" || got.Start != "00:00" || got.End != "24:00" ||
		got.Status != "on" || got.SentToday != 2 || got.MaxPerDay != 3 {
		t.Fatalf("item = %+v", got)
	}
	raw := ""
	{
		req, _ := http.NewRequest("GET", f.http.URL+"/admin/api/reservations", nil)
		resp, _ := http.DefaultClient.Do(req)
		bs, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		raw = string(bs)
	}
	if strings.Contains(raw, "9990004821") {
		t.Fatal("full chat id must not be exposed")
	}
	if f.call(t, "GET", "/admin/api/reservations?q=시청", "", &p); p.Total != 1 || p.Items[0].ID != b.ID {
		t.Fatalf("search = %+v", p)
	}

	// 헤더 없는 쓰기는 거부(CSRF 방어).
	req, _ := http.NewRequest("POST", f.http.URL+fmt.Sprintf("/admin/api/reservations/%d/active", a.ID), strings.NewReader(`{"active":false}`))
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 403 {
		t.Fatalf("no header = %v %v", resp.StatusCode, err)
	}
	if code := f.call(t, "POST", fmt.Sprintf("/admin/api/reservations/%d/active", a.ID), `{"active":false}`, nil); code != 204 {
		t.Fatalf("off = %d", code)
	}
	if r, _ := f.store.Reservation(ctx, a.ID); r.Active {
		t.Fatal("reservation still active")
	}
	if n := f.count(t, `SELECT count(*) FROM admin_audit WHERE actor = 'dev(local)' AND action = 'reservation.off' AND target = $1`, fmt.Sprint(a.ID)); n != 1 {
		t.Fatalf("audit rows = %d", n)
	}
	if f.call(t, "GET", "/admin/api/reservations?status=off", "", &p); p.Total != 1 || p.Items[0].ID != a.ID {
		t.Fatalf("status=off = %+v", p)
	}
	if code := f.call(t, "POST", "/admin/api/reservations/99999/active", `{"active":true}`, nil); code != 404 {
		t.Fatalf("missing = %d", code)
	}
	if n := f.count(t, `SELECT count(*) FROM admin_audit`); n != 1 {
		t.Fatalf("failed action must not be audited, rows = %d", n)
	}
}

func TestDLQRetryAndDiscard(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	a := f.reserve(t, 5551234, "ST100", "146")
	add := func(vehicle string) string {
		id, err := f.rdb.XAdd(ctx, &redis.XAddArgs{Stream: engine.DLQStream, Values: map[string]any{
			"reservationId": fmt.Sprint(a.ID), "chatId": "5551234", "vehicleId": vehicle, "text": "hi",
			"date": "2026-12-22", "detectedAt": "1", "error": "telegram 502", "sourceId": "1-0", "attempts": "4"}}).Result()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, second := add("V1"), add("V2")

	var jobs []DeadJob
	if code := f.call(t, "GET", "/admin/api/dlq", "", &jobs); code != 200 || len(jobs) != 2 {
		t.Fatalf("dlq = %d %+v", code, jobs)
	}
	if j := jobs[1]; j.ID != first || j.RouteNo != "146" || j.ChatTail != "1234" || j.Error != "telegram 502" || j.Attempts != "4" {
		t.Fatalf("job = %+v", j)
	}

	if code := f.call(t, "POST", "/admin/api/dlq/"+first+"/retry", "", nil); code != 204 {
		t.Fatalf("retry = %d", code)
	}
	sent := f.rdb.XRange(ctx, engine.SendStream, "-", "+").Val()
	if len(sent) != 1 || sent[0].Values["vehicleId"] != "V1" || sent[0].Values["chatId"] != "5551234" || sent[0].Values["error"] != nil {
		t.Fatalf("send stream = %+v", sent)
	}
	if code := f.call(t, "POST", "/admin/api/dlq/"+first+"/retry", "", nil); code != 404 {
		t.Fatalf("second retry = %d, want 404", code)
	}
	if code := f.call(t, "POST", "/admin/api/dlq/"+second+"/discard", "", nil); code != 204 {
		t.Fatalf("discard = %d", code)
	}
	if n := f.rdb.XLen(ctx, engine.DLQStream).Val(); n != 0 {
		t.Fatalf("dlq length = %d", n)
	}
	if n := f.rdb.XLen(ctx, engine.SendStream).Val(); n != 1 {
		t.Fatalf("discard must not enqueue, send length = %d", n)
	}
	var audit []AuditEntry
	if f.call(t, "GET", "/admin/api/audit", "", &audit); len(audit) != 2 ||
		audit[0].Action != "dlq.discard" || audit[0].Target != second || audit[1].Action != "dlq.retry" || audit[1].Actor != "dev(local)" ||
		!strings.Contains(string(audit[1].Detail), `"vehicleId":"V1"`) {
		t.Fatalf("audit = %+v", audit)
	}
}

func TestLoadTests(t *testing.T) {
	f := setup(t)
	if _, err := f.store.Pool.Exec(context.Background(), `
INSERT INTO load_test_runs (reservations, stops, engines, send_workers, sent, p50_ms, p95_ms)
VALUES (100000, 2000, 2, 32, 81198, 2900, 9800), (100000, 2000, 4, 32, 81220, 1700, 4100)`); err != nil {
		t.Fatal(err)
	}
	var runs []LoadTestRun
	if code := f.call(t, "GET", "/admin/api/loadtests", "", &runs); code != 200 || len(runs) != 2 {
		t.Fatalf("loadtests = %d %+v", code, runs)
	}
	for _, r := range runs {
		if r.Passed != (r.P95Ms <= 5000) {
			t.Errorf("run %+v passed = %v", r, r.Passed)
		}
	}
}

// ---- 인증(컨테이너 불필요) ----

func TestAuthFromEnv(t *testing.T) {
	env := func(kv ...string) func(string) string {
		m := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) string { return m[k] }
	}
	if _, err := AuthFromEnv(env("ADMIN_DEV_NOAUTH", "1", "APP_ENV", "production")); err == nil {
		t.Error("dev no-auth outside local must fail")
	}
	if _, err := AuthFromEnv(env("ADMIN_DEV_NOAUTH", "1")); err == nil {
		t.Error("dev no-auth without APP_ENV must fail")
	}
	if a, err := AuthFromEnv(env("ADMIN_DEV_NOAUTH", "1", "APP_ENV", "local")); err != nil || !a.DevNoAuth {
		t.Errorf("local dev = %+v %v", a, err)
	}
	if a, err := AuthFromEnv(env()); a != nil || err != nil {
		t.Errorf("unconfigured = %+v %v, want admin off", a, err)
	}
	if _, err := AuthFromEnv(env("GITHUB_CLIENT_ID", "id", "ADMIN_GITHUB_ALLOW", "x", "ADMIN_BASE_URL", "http://x")); err == nil {
		t.Error("missing secret must fail")
	}
	a, err := AuthFromEnv(env("GITHUB_CLIENT_ID", "id", "GITHUB_CLIENT_SECRET", "s", "ADMIN_SESSION_KEY", strings.Repeat("k", 32),
		"ADMIN_GITHUB_ALLOW", " Dkan56-Hub ", "ADMIN_BASE_URL", "https://admin.example/"))
	if err != nil || a.DevNoAuth || a.Allow[0] != "dkan56-hub" || a.BaseURL != "https://admin.example" || !a.secure() {
		t.Errorf("oauth = %+v %v", a, err)
	}
}

// 가짜 GitHub: code "good"이면 dkan56-hub, 그 밖은 someone-else로 로그인한다.
func fakeGitHub(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("client_secret") != "secret" {
			http.Error(w, "bad client", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "tok-" + r.Form.Get("code")})
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		login := "someone-else"
		if r.Header.Get("Authorization") == "Bearer tok-good" {
			login = "dkan56-hub"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"login": login})
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func TestOAuthLogin(t *testing.T) {
	gh := fakeGitHub(t)
	a := &Auth{ClientID: "id", ClientSecret: "secret", Allow: []string{"dkan56-hub"}, Key: []byte(strings.Repeat("k", 32)),
		BaseURL: "http://admin.test", GitHubURL: gh.URL, GitHubAPI: gh.URL, HTTP: gh.Client()}
	srv := httptest.NewServer((&Server{Auth: a, Env: "test"}).Handler())
	defer srv.Close()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	get := func(path string, cookies ...*http.Cookie) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	session := func(resp *http.Response) *http.Cookie {
		for _, c := range resp.Cookies() {
			if c.Name == sessionCookie && c.Value != "" {
				return c
			}
		}
		return nil
	}

	// 인증 없는 요청 거부.
	for _, p := range []string{"/admin/api/me", "/admin/api/dashboard", "/admin/api/reservations", "/admin/api/dlq"} {
		if resp := get(p); resp.StatusCode != 401 {
			t.Errorf("%s without session = %d, want 401", p, resp.StatusCode)
		}
	}

	resp := get("/admin/auth/login")
	loc, _ := url.Parse(resp.Header.Get("Location"))
	state := loc.Query().Get("state")
	if resp.StatusCode != 302 || !strings.HasPrefix(loc.String(), gh.URL+"/login/oauth/authorize") || state == "" ||
		loc.Query().Get("redirect_uri") != "http://admin.test/admin/auth/callback" {
		t.Fatalf("login redirect = %d %s", resp.StatusCode, loc)
	}
	var stateC *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == stateCookie {
			stateC = c
		}
	}
	if stateC == nil || !stateC.HttpOnly || stateC.SameSite != http.SameSiteLaxMode {
		t.Fatalf("state cookie = %+v", stateC)
	}

	if resp := get("/admin/auth/callback?code=good&state=forged", stateC); resp.StatusCode != 400 || session(resp) != nil {
		t.Fatalf("forged state = %d", resp.StatusCode)
	}
	// 허용 목록 밖 계정 거부.
	if resp := get("/admin/auth/callback?code=other&state="+state, stateC); resp.StatusCode != 403 || session(resp) != nil {
		t.Fatalf("outsider = %d, cookie %v", resp.StatusCode, session(resp))
	}
	resp = get("/admin/auth/callback?code=good&state="+state, stateC)
	sc := session(resp)
	if resp.StatusCode != 302 || sc == nil || !sc.HttpOnly || sc.SameSite != http.SameSiteLaxMode || sc.Path != "/admin/" {
		t.Fatalf("allowed login = %d, cookie %+v", resp.StatusCode, sc)
	}

	req, _ := http.NewRequest("GET", srv.URL+"/admin/api/me", nil)
	req.AddCookie(sc)
	me, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var who struct{ Login string }
	_ = json.NewDecoder(me.Body).Decode(&who)
	me.Body.Close()
	if me.StatusCode != 200 || who.Login != "dkan56-hub" {
		t.Fatalf("me = %d %+v", me.StatusCode, who)
	}

	tampered := *sc
	tampered.Value = strings.Replace(sc.Value, ".", "x.", 1)
	if resp := get("/admin/api/me", &tampered); resp.StatusCode != 401 {
		t.Errorf("tampered cookie = %d", resp.StatusCode)
	}
	// 다른 키로 서명한 쿠키(예: 키 교체 후)도 거부.
	other := &Auth{Key: []byte(strings.Repeat("z", 32))}
	forged := &http.Cookie{Name: sessionCookie, Value: other.newSession("dkan56-hub", time.Now())}
	if resp := get("/admin/api/me", forged); resp.StatusCode != 401 {
		t.Errorf("forged cookie = %d", resp.StatusCode)
	}
	expired := &http.Cookie{Name: sessionCookie, Value: a.newSession("dkan56-hub", time.Now().Add(-sessionTTL-time.Minute))}
	if resp := get("/admin/api/me", expired); resp.StatusCode != 401 {
		t.Errorf("expired cookie = %d", resp.StatusCode)
	}
}
