package engine

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/postgres"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/telegram"
)

// handleSend는 알림 1건을 보낸다. 속도 제한을 지키고, 실패하면 간격을 늘려 다시 보낸다.
// 계속 실패하면 DLQ로 옮기고, 403(차단)이면 그 사용자의 예약을 일시 중지한다.
func (e *Engine) handleSend(ctx context.Context, m redis.Message) error {
	f := func(k string) string { s, _ := m.Values[k].(string); return s }
	chat, _ := strconv.ParseInt(f("chatId"), 10, 64)
	resID, _ := strconv.ParseInt(f("reservationId"), 10, 64)
	detected, _ := strconv.ParseInt(f("detectedAt"), 10, 64)
	remaining, _ := strconv.Atoi(f("remainingStops"))
	record := func(result string, attempts int, delay time.Duration) {
		err := e.Store.RecordDelivery(ctx, postgres.Delivery{
			ReservationID: resID, Date: f("date"), VehicleID: f("vehicleId"), SentAt: time.Now(),
			Delay: delay, Result: result, Attempts: attempts, RemainingStops: remaining,
		})
		if err != nil {
			slog.Error("send: record delivery", "reservation", resID, "err", err) // 알림은 이미 처리됐다
		}
	}

	var err error
	backoff := e.Cfg.RetryBase
	for attempt := 1; attempt <= e.Cfg.SendAttempts; attempt++ {
		if err = e.limiter.Wait(ctx, f("chatId")); err != nil {
			return err // Redis 오류: ACK하지 않고 다시 처리
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = e.TG.Send(cctx, chat, f("text"))
		cancel()
		if err == nil {
			delay := time.Since(time.UnixMilli(detected))
			e.Metrics.observeSent(delay)
			record("sent", attempt, delay)
			return nil
		}
		if errors.Is(err, telegram.ErrBlocked) {
			n, perr := e.Store.PauseChat(ctx, chat)
			if perr != nil {
				return perr
			}
			e.Metrics.Blocked.Add(1)
			record("blocked", attempt, 0)
			slog.Warn("send: blocked by user, reservations paused", "chat", chat, "paused", n)
			return nil
		}
		wait := backoff
		var ra *telegram.RetryAfterError
		if errors.As(err, &ra) {
			wait = ra.After
		}
		slog.Warn("send: retry", "chat", chat, "attempt", attempt, "wait", wait, "err", err)
		if attempt < e.Cfg.SendAttempts {
			time.Sleep(wait)
			backoff *= 2
		}
	}
	e.Metrics.DeadLettered.Add(1)
	values := map[string]any{"error": err.Error(), "sourceId": m.ID, "attempts": e.Cfg.SendAttempts}
	for k, v := range m.Values {
		values[k] = v
	}
	slog.Error("send: moved to DLQ", "chat", chat, "reservation", resID, "err", err)
	return redis.Add(ctx, e.RDB, DLQStream, streamMax, values)
}
