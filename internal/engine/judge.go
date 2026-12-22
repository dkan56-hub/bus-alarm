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
//
// 다음 버스 기준: 예약을 그날 처음 판정할 때(등록 직후나 감시 시간대 시작) 이미 조건 안에 있던 차량은
// 지금 막 지나가는 버스라 탈 수 없으므로 알리지 않고 멱등 키만 잡아 "이미 본 차량"으로 둔다.
// 그다음 판정부터 조건 안에 새로 들어온 차량을 알린다. 그날 처음 판정했다는 표시는 seen:{예약}:{날짜}.
//
// Redis 오류면 오류를 돌려줘 작업을 다시 처리하게 한다(멱등 키 덕분에 이미 넣은 건 다시 안 넣는다).
func (e *Engine) judge(ctx context.Context, job PollJob, arrivals []domain.Arrival) error {
	now := strconv.FormatInt(time.Now().UnixMilli(), 10)
	for _, r := range job.Reservations {
		firstLook, err := e.firstLook(ctx, r, job.Date, arrivals)
		if err != nil {
			return err
		}
		if firstLook {
			continue
		}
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
					"text":           domain.Message(a.RouteNo, r.StopName, a.RemainingStops, a.Minutes),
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

// firstLook은 예약을 그날 처음 판정하는 것이면 조건 안 차량의 멱등 키를 잡고(알리지 않음) true를 돌려준다.
// 키를 먼저 잡고 표시를 나중에 남긴다: 그 사이에 죽으면 다시 처리할 때 다시 첫 판정이 된다(알림 누락·오발송 없음).
func (e *Engine) firstLook(ctx context.Context, r domain.Reservation, date string, arrivals []domain.Arrival) (bool, error) {
	key := "seen:" + strconv.FormatInt(r.ID, 10) + ":" + date
	n, err := e.RDB.Exists(ctx, key).Result()
	if err != nil || n > 0 {
		return false, err
	}
	for _, a := range arrivals {
		if r.ShouldNotify(a) {
			if err := e.RDB.SetNX(ctx, domain.SentKey(r.ID, date, a.VehicleID), "seen", sentTTL).Err(); err != nil {
				return false, err
			}
			e.Metrics.FirstLookSkipped.Add(1)
		}
	}
	return true, e.RDB.Set(ctx, key, "1", sentTTL).Err()
}
