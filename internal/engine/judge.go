package engine

import (
	"context"
	"strconv"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
)

// judge는 정류소 결과를 예약마다 펼쳐 조건을 보고, 처음 보는 (예약, 날짜, 차량)만 발송 큐에 넣는다.
// 예약 하나는 하루 MaxPerDay번까지만 알린다.
// Redis 오류면 오류를 돌려줘 작업을 다시 처리하게 한다(멱등 키 덕분에 이미 넣은 건 다시 안 넣는다).
func (e *Engine) judge(ctx context.Context, job PollJob, arrivals []domain.Arrival) error {
	now := strconv.FormatInt(time.Now().UnixMilli(), 10)
	for _, r := range job.Reservations {
		for _, a := range arrivals {
			if !r.ShouldNotify(a) {
				continue
			}
			res, err := redis.EnqueueOnce(ctx, e.RDB, domain.SentKey(r.ID, job.Date, a.VehicleID),
				"daily:"+strconv.FormatInt(r.ID, 10)+":"+job.Date, e.Cfg.MaxPerDay, sentTTL, SendStream, streamMax,
				map[string]string{
					"reservationId":  strconv.FormatInt(r.ID, 10),
					"chatId":         strconv.FormatInt(r.ChatID, 10),
					"date":           job.Date,
					"vehicleId":      a.VehicleID,
					"remainingStops": strconv.Itoa(a.RemainingStops),
					"text":           domain.Message(a.RouteNo, r.StopName, a.RemainingStops),
					"detectedAt":     now,
				})
			if err != nil {
				return err
			}
			if res == redis.DailyCapped {
				e.Metrics.DailyCapped.Add(1)
				break // 이 예약은 오늘 상한에 닿았다
			}
		}
	}
	return nil
}
