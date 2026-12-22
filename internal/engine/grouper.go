package engine

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/domain"
)

// PollJob은 정류소 하나에 대한 조회 작업이다. 그 정류소를 감시하는 예약을 모두 담아
// 조회 워커가 DB 없이 판정까지 하게 한다.
type PollJob struct {
	StopID       string               `json:"stopId"`
	Date         string               `json:"date"` // 서울 기준, 멱등 키에 쓴다
	At           time.Time            `json:"at"`   // 스케줄 시각. 오래된 작업은 버린다
	Reservations []domain.Reservation `json:"reservations"`
}

func (j PollJob) encode() string {
	b, _ := json.Marshal(j)
	return string(b)
}

// GroupByStop은 같은 정류소 예약을 작업 하나로 묶는다. 공공 API 호출 수가 예약 수가 아니라 정류소 수에 비례한다.
func GroupByStop(rs []domain.Reservation, now time.Time) []PollJob {
	byStop := map[string]*PollJob{}
	for _, r := range rs {
		j := byStop[r.StopID]
		if j == nil {
			j = &PollJob{StopID: r.StopID, Date: domain.ServiceDate(now), At: now}
			byStop[r.StopID] = j
		}
		j.Reservations = append(j.Reservations, r)
	}
	out := make([]PollJob, 0, len(byStop))
	for _, j := range byStop {
		out = append(out, *j)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].StopID < out[b].StopID })
	return out
}
