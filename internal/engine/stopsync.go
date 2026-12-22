package engine

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/busapi"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/postgres"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
)

// stopSyncLoop은 정류소 마스터를 하루 1회 동기화한다. 시작하자마자 한 번 보고, 이후 1시간마다
// 그날(서울) 잠금 `lock:stopsync:{날짜}`를 잡은 엔진 1대만 돈다. 실패하면 잠금을 풀어 다음 시간에 다시 한다
// (한도 초과면 그날은 다시 하지 않는다).
func (e *Engine) stopSyncLoop(ctx context.Context) {
	if e.Stops == nil {
		return
	}
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		key := "lock:stopsync:" + time.Now().In(domain.Seoul).Format("2006-01-02")
		if ok, err := redis.TryLock(ctx, e.RDB, key, e.Cfg.Consumer, 25*time.Hour); err == nil && ok {
			if err := e.SyncStops(ctx); err != nil {
				slog.Error("stop sync", "err", err)
				if !errors.Is(err, busapi.ErrQuota) {
					e.RDB.Del(context.WithoutCancel(ctx), key)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// SyncStops는 노선 목록 → 노선별 경유 정류소를 받아 stops·routes·stop_routes에 upsert한다.
// 정류소의 다음 정류소(next_stop)는 같은 이름의 양쪽 정류소를 구분하는 진행 방향으로 쓴다.
//
// 호출 수 = 노선 목록 10 + 노선 수. 서울 노선은 1,355개(2026-12-22)라 개발계정 하루 한도 1,000을 넘는다.
// 그래서 하루 SyncDailyCalls(기본 900) 안에서 한 번도 안 한 노선 → 가장 오래전에 한 노선 순서로 나눠서 돈다.
// 첫날 890개, 둘째 날 나머지 465개 + 오래된 425개. 노선마다 약 1.5일에 한 번 새로 고친다.
// ponytail: 없어진 정류소·노선은 지우지 않는다(예약이 참조). 폐지 노선 정리는 운영 중 필요해지면.
func (e *Engine) SyncStops(ctx context.Context) error {
	start := time.Now()
	routes, err := e.Stops.Routes(ctx)
	if err != nil {
		return err
	}
	calls := busapi.RouteListCalls
	synced, err := e.Store.RouteSyncedAt(ctx)
	if err != nil {
		return err
	}
	// 안 한 노선(zero time)이 먼저, 그다음 오래된 순.
	slices.SortStableFunc(routes, func(a, b busapi.Route) int { return synced[a.ID].Compare(synced[b.ID]) })
	if n := e.Cfg.SyncDailyCalls - calls; n < len(routes) {
		routes = routes[:max(n, 0)]
	}
	stops, failed := 0, 0
	for _, r := range routes {
		rs, err := e.Stops.RouteStops(ctx, r.ID)
		calls++
		if errors.Is(err, busapi.ErrQuota) || errors.Is(err, busapi.ErrAuth) || ctx.Err() != nil {
			return errors.Join(err, ctx.Err())
		}
		if err != nil {
			failed++
			slog.Warn("stop sync: route", "route", r.Name, "err", err)
			continue
		}
		rows := make([]postgres.StopRow, len(rs))
		for i, s := range rs {
			rows[i] = postgres.StopRow{ID: s.ArsID, Name: s.Name}
			if i+1 < len(rs) {
				rows[i].Next = rs[i+1].Name
			}
		}
		if err := e.Store.UpsertRouteStops(ctx, r.ID, r.Name, rows); err != nil {
			return err
		}
		stops += len(rows)
	}
	never := 0
	for _, r := range routes {
		if synced[r.ID].IsZero() {
			never++
		}
	}
	slog.Info("stop sync done", "routesSynced", len(routes), "newRoutes", never, "routeStops", stops,
		"failedRoutes", failed, "calls", calls, "budget", e.Cfg.SyncDailyCalls, "took", time.Since(start).Round(time.Second))
	return nil
}
