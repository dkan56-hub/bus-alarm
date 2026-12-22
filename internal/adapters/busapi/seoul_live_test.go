//go:build live

package busapi

// 실제 서울 버스 API 확인. 키가 있을 때만 직접 돌린다(CI에서는 태그가 없어 컴파일되지 않는다).
//
//	set -a; . ./.env; set +a; go test -tags live -run Live -v ./internal/adapters/busapi/

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"
	"time"
)

func live(t *testing.T) *Seoul {
	key := os.Getenv("BUS_API_KEY")
	if key == "" {
		t.Skip("BUS_API_KEY 없음")
	}
	return &Seoul{Key: key, HTTP: &http.Client{Timeout: 20 * time.Second}}
}

// 정류소정보조회(15000303) getStationByUid. 강남역10번출구(22173).
func TestLiveArrivals(t *testing.T) {
	ars := os.Getenv("LIVE_ARS_ID")
	if ars == "" {
		ars = "22173"
	}
	a, err := live(t).Arrivals(context.Background(), ars)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("arrivals: %d", len(a))
	for _, x := range a {
		t.Logf("  route %s remaining %d (vehicle id %d chars)", x.RouteNo, x.RemainingStops, len(x.VehicleID))
	}
}

// 노선정보조회(15000193) getBusRouteList + getStaionByRoute. 별도 활용 신청이 필요하다.
func TestLiveRoutes(t *testing.T) {
	s := live(t)
	routes, err := s.Routes(context.Background())
	if errors.Is(err, ErrAuth) {
		t.Fatal("노선정보조회 서비스 인증 실패: data.go.kr에서 '서울특별시_노선정보조회 서비스' 활용 신청을 확인하세요")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("routes: %d", len(routes))
	if len(routes) < 300 {
		t.Errorf("노선이 %d개뿐: 검색어 0~9로 전체가 안 나올 수 있다", len(routes))
	}
	stops, err := s.RouteStops(context.Background(), routes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("route %s stops: %d", routes[0].Name, len(stops))
}
