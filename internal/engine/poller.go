package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/busapi"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
)

// handlePoll은 정류소 작업 하나를 처리한다: 도착 정보를 (캐시 또는 공공 API 1회로) 얻고 판정한다.
// 조회 실패·한도 초과는 ACK하고 넘어간다. 다음 분에 스케줄러가 다시 넣는다.
func (e *Engine) handlePoll(ctx context.Context, m redis.Message) error {
	raw, _ := m.Values["job"].(string)
	var job PollJob
	if err := json.Unmarshal([]byte(raw), &job); err != nil {
		slog.Error("poll: bad job, dropped", "id", m.ID, "err", err)
		return nil
	}
	if time.Since(job.At) > 2*e.Cfg.Tick {
		slog.Warn("poll: stale job dropped", "stop", job.StopID, "at", job.At)
		return nil
	}
	arrivals, err := e.Arrivals(ctx, job.StopID, job.Date)
	if err != nil {
		slog.Error("poll: arrivals", "stop", job.StopID, "err", err)
		return nil
	}
	return e.judge(ctx, job, arrivals)
}

// QuotaKey는 그날(서울) 공공 API 호출 수 카운터다. 엔진과 봇의 /now가 함께 쓴다.
func QuotaKey(date string) string { return "quota:busapi:" + date }

// QuotaBelow는 그날 남은 호출이 하루 한도의 percent%보다 적은지 본다.
func (e *Engine) QuotaBelow(ctx context.Context, date string, percent int) (bool, error) {
	used, err := e.RDB.Get(ctx, QuotaKey(date)).Int64()
	if err != nil && !errors.Is(err, redis.Nil) {
		return false, err
	}
	return (e.Cfg.DailyLimit-used)*100 < e.Cfg.DailyLimit*int64(percent), nil
}

// Arrivals는 캐시를 먼저 보고, 없으면 하루 한도 안에서 공공 API를 부른다. 조회 워커와 봇의 /now가 함께 쓴다.
func (e *Engine) Arrivals(ctx context.Context, stopID, date string) ([]domain.Arrival, error) {
	key := "arrivals:" + stopID
	if b, err := e.RDB.Get(ctx, key).Bytes(); err == nil {
		var a []domain.Arrival
		if json.Unmarshal(b, &a) == nil {
			e.Metrics.CacheHits.Add(1)
			e.stat(ctx, StatCacheHit)
			return a, nil
		}
	}
	quotaKey := QuotaKey(date)
	ok, used, err := redis.TakeQuota(ctx, e.RDB, quotaKey, e.Cfg.DailyLimit, 48*time.Hour)
	if err != nil {
		return nil, err
	}
	if !ok {
		e.Metrics.BusSkipped.Add(1)
		return nil, fmt.Errorf("daily bus api limit reached (%d/%d), skipped", used, e.Cfg.DailyLimit)
	}
	e.Metrics.BusCalls.Add(1)
	e.stat(ctx, StatBusCall)
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	a, err := e.Bus.Arrivals(cctx, stopID)
	if err != nil {
		e.stat(ctx, StatBusError) // 관리 대시보드는 종류 구분 없이 센다
	}
	switch {
	case errors.Is(err, busapi.ErrQuota):
		// 공공 API가 한도 초과라고 답하면 오늘 남은 호출을 모두 멈춘다(모든 엔진이 같은 카운터를 본다).
		e.Metrics.BusQuotaErrors.Add(1)
		e.RDB.Set(ctx, quotaKey, e.Cfg.DailyLimit, 48*time.Hour)
		return nil, err
	case errors.Is(err, busapi.ErrAuth):
		e.Metrics.BusAuthErrors.Add(1)
		return nil, err
	case err != nil:
		e.Metrics.BusErrors.Add(1)
		return nil, err
	}
	b, _ := json.Marshal(a)
	if err := e.RDB.Set(ctx, key, b, e.Cfg.CacheTTL).Err(); err != nil {
		slog.Warn("poll: cache set", "err", err)
	}
	return a, nil
}
