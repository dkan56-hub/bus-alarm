// Package busapi는 버스 도착 정보 API 클라이언트다. BUS_API_MODE=fake면 이 파일의 가짜 서버·클라이언트,
// seoul이면 seoul.go(서울 버스정보 Open API)를 쓴다.
package busapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync"

	"github.com/dkan56-hub/bus-alarm/internal/domain"
)

// Client는 가짜 서버(Fake)용 클라이언트다.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// Arrivals는 정류소 하나의 도착 예정 버스 목록을 가져온다.
func (c *Client) Arrivals(ctx context.Context, stopID string) ([]domain.Arrival, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/arrivals?stopId="+url.QueryEscape(stopID), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("bus api: status %d", resp.StatusCode)
	}
	var body struct {
		Arrivals []domain.Arrival `json:"arrivals"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	return body.Arrivals, nil
}

// Fake는 정류소별 도착 정보를 메모리에 두고 돌려주는 가짜 공공 API다.
// GET /arrivals?stopId=…  조회,  PUT /arrivals?stopId=…  (본문 {"arrivals":[…]}) 설정,
// GET /calls  정류소별 조회 횟수.
type Fake struct {
	mu       sync.Mutex
	arrivals map[string][]domain.Arrival
	calls    map[string]int
}

func NewFake(initial map[string][]domain.Arrival) *Fake {
	if initial == nil {
		initial = map[string][]domain.Arrival{}
	}
	return &Fake{arrivals: initial, calls: map[string]int{}}
}

func (f *Fake) Set(stopID string, a []domain.Arrival) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.arrivals[stopID] = a
}

func (f *Fake) Calls(stopID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[stopID]
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	stop := r.URL.Query().Get("stopId")
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == "/arrivals" && r.Method == http.MethodGet:
		f.calls[stop]++
		_ = json.NewEncoder(w).Encode(map[string]any{"arrivals": f.arrivals[stop]})
	case r.URL.Path == "/arrivals" && r.Method == http.MethodPut:
		var body struct {
			Arrivals []domain.Arrival `json:"arrivals"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.arrivals[stop] = body.Arrivals
	case r.URL.Path == "/calls":
		_ = json.NewEncoder(w).Encode(f.calls)
	default:
		http.NotFound(w, r)
	}
}
