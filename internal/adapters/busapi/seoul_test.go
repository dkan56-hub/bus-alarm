package busapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/dkan56-hub/bus-alarm/internal/domain"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// testdata/getStationByUid.xml은 실제 응답(강남역10번출구 22173, 2026-12-22 20:08 KST)이다.
func TestSeoulArrivalsFromRealResponse(t *testing.T) {
	items, err := parseSeoul(200, fixture(t, "getStationByUid.xml"))
	if err != nil {
		t.Fatal(err)
	}
	got := seoulArrivals(items)
	want := []domain.Arrival{
		{RouteNo: "640", VehicleID: "114050141", RemainingStops: 4, Minutes: 14},
		{RouteNo: "640", VehicleID: "114050250", RemainingStops: 10, Minutes: 27},
		{RouteNo: "4312", VehicleID: "122014053", RemainingStops: 9, Minutes: 25},
		{RouteNo: "4312", VehicleID: "122014070", RemainingStops: 13, Minutes: 33},
		{RouteNo: "9711", VehicleID: "111021411", RemainingStops: 2, Minutes: 4},
		{RouteNo: "9711", VehicleID: "111021324", RemainingStops: 4, Minutes: 15},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("arrivals\n got %+v\nwant %+v", got, want)
	}
}

func TestSeoulResultCodes(t *testing.T) {
	xmlCode := func(code string) []byte {
		return []byte(`<?xml version="1.0"?><ServiceResult><msgHeader><headerCd>` + code + `</headerCd><headerMsg>m</headerMsg></msgHeader><msgBody/></ServiceResult>`)
	}
	for _, tc := range []struct {
		name   string
		status int
		body   []byte
		want   error // nil이면 오류 없이 빈 결과
		other  bool  // 구분 안 된 오류
	}{
		{"결과 없음(실제 응답)", 200, fixture(t, "getStationByUid_none.xml"), nil, false},
		{"도착 정보 없음", 200, xmlCode("23"), nil, false},
		{"미등록 키(실제 401 응답)", 401, fixture(t, "unauthorized.json"), ErrAuth, false},
		{"등록되지 않은 키", 200, xmlCode("6"), ErrAuth, false},
		{"사용 중지 키", 200, xmlCode("7"), ErrAuth, false},
		{"요청 제한 초과", 200, xmlCode("8"), ErrQuota, false},
		{"게이트웨이 429", 429, nil, ErrQuota, false},
		{"시스템 에러", 200, xmlCode("1"), nil, true},
		{"500", 500, nil, nil, true},
	} {
		items, err := parseSeoul(tc.status, tc.body)
		switch {
		case tc.other && (err == nil || errors.Is(err, ErrAuth) || errors.Is(err, ErrQuota)):
			t.Errorf("%s: err = %v, want other error", tc.name, err)
		case !tc.other && !errors.Is(err, tc.want):
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		case tc.want == nil && !tc.other && len(items) != 0:
			t.Errorf("%s: items = %d, want 0", tc.name, len(items))
		}
	}
}

func TestRemainingStops(t *testing.T) {
	for msg, want := range map[string]int{
		"26분후[7번째 전]": 7, "10분1초후 [6번째 전]": 6, "곧 도착": 0, "[막차] 3분후[1번째 전]": 1,
		"출발대기": -1, "운행종료": -1, "회차대기": -1, "": -1,
	} {
		n, ok := RemainingStops(msg)
		if !ok {
			n = -1
		}
		if n != want {
			t.Errorf("RemainingStops(%q) = %d, want %d", msg, n, want)
		}
	}
}

func TestSeoulRouteStopsSortedAndFiltered(t *testing.T) {
	items, err := parseSeoul(200, fixture(t, "getStaionByRoute.xml"))
	if err != nil {
		t.Fatal(err)
	}
	got := seoulRouteStops(items)
	want := []RouteStop{{ArsID: "23813", Name: "강남역"}, {ArsID: "22173", Name: "강남역10번출구"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// Routes는 검색어 0~9 결과를 합치고 노선 ID로 중복을 뺀다. 인코딩 키는 풀어서 보낸다. 오류에 키가 나오지 않는다.
func TestSeoulClient(t *testing.T) {
	var keys, searches []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.URL.Query().Get("serviceKey"))
		searches = append(searches, r.URL.Query().Get("strSrch"))
		_, _ = w.Write(fixture(t, "getBusRouteList.xml"))
	}))
	defer srv.Close()
	s := &Seoul{BaseURL: srv.URL, Key: "a%2Bb%3D%3D", HTTP: srv.Client()}
	routes, err := s.Routes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := []Route{{"100100022", "146"}, {"100100097", "640"}}; !reflect.DeepEqual(routes, want) {
		t.Fatalf("routes = %+v", routes)
	}
	if len(searches) != 10 || searches[0] != "0" || searches[9] != "9" || keys[0] != "a+b==" {
		t.Fatalf("searches = %v, key = %q", searches, keys[0])
	}

	dead := &Seoul{BaseURL: "http://127.0.0.1:1", Key: "SECRET-KEY", HTTP: srv.Client()}
	if _, err := dead.Arrivals(context.Background(), "22173"); err == nil || strings.Contains(err.Error(), "SECRET-KEY") {
		t.Fatalf("err = %v (must not contain key)", err)
	}
}

func TestMinutes(t *testing.T) {
	for msg, want := range map[string]int{
		"26분후[7번째 전]": 26, "10분1초후 [6번째 전]": 10, "3분40초후[2번째 전]": 4, "45초후[1번째 전]": 1, "10초후": 1,
		"[막차] 3분후[1번째 전]": 3, "곧 도착": 0, "출발대기": 0, "운행종료": 0,
	} {
		if got := Minutes(msg); got != want {
			t.Errorf("Minutes(%q) = %d, want %d", msg, got, want)
		}
	}
}
