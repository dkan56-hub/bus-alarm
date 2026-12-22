package engine

import (
	"context"
	"log/slog"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
)

func (e *Engine) scheduleLoop(ctx context.Context) {
	t := time.NewTicker(e.Cfg.Tick)
	defer t.Stop()
	for {
		if _, err := e.ScheduleOnce(ctx, time.Now()); err != nil && ctx.Err() == nil {
			slog.Error("schedule", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ScheduleOnce는 now가 속한 1분 동안 한 번만(엔진이 여러 대여도) 감시 중인 예약을 정류소별로 묶어
// 조회 큐에 넣는다. 넣은 작업 수를 돌려준다. 이번 분을 다른 엔진이 이미 맡았으면 0.
func (e *Engine) ScheduleOnce(ctx context.Context, now time.Time) (int, error) {
	lock := "lock:schedule:" + now.UTC().Format("200601021504")
	ok, err := redis.TryLock(ctx, e.RDB, lock, e.Cfg.Consumer, 2*time.Minute)
	if err != nil || !ok {
		return 0, err
	}
	all, err := e.Store.ActiveReservations(ctx, domain.ServiceDate(now))
	if err != nil {
		return 0, err
	}
	var watching []domain.Reservation
	for _, r := range all {
		if r.WatchingAt(now) {
			watching = append(watching, r)
		}
	}
	jobs := GroupByStop(watching, now)
	for _, j := range jobs {
		if err := redis.Add(ctx, e.RDB, PollStream, streamMax, map[string]any{"job": j.encode()}); err != nil {
			return 0, err
		}
	}
	slog.Info("scheduled", "reservations", len(watching), "stops", len(jobs))
	return len(jobs), nil
}
