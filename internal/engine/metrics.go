package engine

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
)

// Metrics는 이 엔진 프로세스의 누적 값이다. /metrics 에 Prometheus 텍스트 형식으로 낸다.
// 큐 길이는 Redis에서 읽으므로 엔진이 여러 대여도 같은 값이다.
type Metrics struct {
	BusCalls, BusSkipped, BusErrors, CacheHits atomic.Int64
	BusAuthErrors, BusQuotaErrors              atomic.Int64
	FirstLookSkipped                           atomic.Int64 // 첫 판정 때 이미 조건 안이라 알리지 않은 차량
	Sent, DeadLettered, Blocked, DailyCapped   atomic.Int64
	delaySumMs, delayCount                     atomic.Int64
}

func (m *Metrics) observeSent(d time.Duration) {
	m.Sent.Add(1)
	m.delaySumMs.Add(d.Milliseconds())
	m.delayCount.Add(1)
}

// 관리 페이지가 읽는 값. 엔진이 여러 대여도 합쳐 보이도록 Redis에 둔다.
const (
	EnginesKey   = "engines" // ZSET: 엔진 이름 → 마지막 하트비트(unix 초)
	StatBusCall  = "busapi_call"
	StatBusError = "busapi_error"
	StatCacheHit = "cache_hit"
	statTTL      = 2 * time.Hour
)

// StatKey는 분 단위 카운터 키다(UTC 분). 관리 API가 최근 60개를 더해 "최근 1시간"을 낸다.
func StatKey(name string, t time.Time) string {
	return "stat:" + name + ":" + t.UTC().Format("200601021504")
}

// NowCountKey는 그날(서울) 봇이 답한 「지금 보기」(/now) 수다. 관리 대시보드가 읽는다.
func NowCountKey(date string) string { return "now:count:" + date }

func (e *Engine) stat(ctx context.Context, name string) {
	k := StatKey(name, time.Now())
	pipe := e.RDB.Pipeline()
	pipe.Incr(ctx, k)
	pipe.Expire(ctx, k, statTTL)
	if _, err := pipe.Exec(ctx); err != nil {
		slog.Warn("stat", "name", name, "err", err)
	}
}

// heartbeat는 살아 있는 엔진 목록(EnginesKey)에 이름을 남긴다. 종료하면 지운다.
func (e *Engine) heartbeat(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		e.RDB.ZAdd(context.WithoutCancel(ctx), EnginesKey, redis.Z{Score: float64(time.Now().Unix()), Member: e.Cfg.Consumer})
		select {
		case <-ctx.Done():
			e.RDB.ZRem(context.WithoutCancel(ctx), EnginesKey, e.Cfg.Consumer)
			return
		case <-t.C:
		}
	}
}

// MetricsHandler는 /metrics 응답이다.
func (e *Engine) MetricsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		m := e.Metrics
		counter := func(name, help string, v int64) {
			fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n%s %d\n", name, help, name, name, v)
		}
		counter("busalarm_busapi_calls_total", "Public bus API calls.", m.BusCalls.Load())
		counter("busalarm_busapi_skipped_total", "Polls skipped because the daily API limit was reached.", m.BusSkipped.Load())
		fmt.Fprintf(w, "# HELP busalarm_busapi_errors_total Failed public bus API calls.\n# TYPE busalarm_busapi_errors_total counter\n")
		fmt.Fprintf(w, "busalarm_busapi_errors_total{kind=\"auth\"} %d\nbusalarm_busapi_errors_total{kind=\"quota\"} %d\nbusalarm_busapi_errors_total{kind=\"other\"} %d\n",
			m.BusAuthErrors.Load(), m.BusQuotaErrors.Load(), m.BusErrors.Load())
		counter("busalarm_busapi_cache_hits_total", "Polls served from the arrivals cache.", m.CacheHits.Load())
		counter("busalarm_sent_total", "Notifications delivered to Telegram.", m.Sent.Load())
		counter("busalarm_dead_lettered_total", "Notifications moved to the DLQ.", m.DeadLettered.Load())
		counter("busalarm_daily_capped_total", "Alerts not sent because the reservation hit its daily cap.", m.DailyCapped.Load())
		counter("busalarm_first_look_skipped_total", "Vehicles already within range on a reservation's first look of the day (not alerted).", m.FirstLookSkipped.Load())
		counter("busalarm_blocked_total", "Sends rejected with 403 (user paused).", m.Blocked.Load())
		fmt.Fprintf(w, "# HELP busalarm_send_delay_seconds Detection to Telegram response.\n# TYPE busalarm_send_delay_seconds summary\n")
		fmt.Fprintf(w, "busalarm_send_delay_seconds_sum %.3f\nbusalarm_send_delay_seconds_count %d\n",
			float64(m.delaySumMs.Load())/1000, m.delayCount.Load())

		fmt.Fprintf(w, "# HELP busalarm_queue_lag Entries not yet read by the engine group.\n# TYPE busalarm_queue_lag gauge\n")
		fmt.Fprintf(w, "# HELP busalarm_queue_pending Entries read but not acknowledged.\n# TYPE busalarm_queue_pending gauge\n")
		for _, s := range []string{PollStream, SendStream} {
			lag, pending, err := redis.Backlog(r.Context(), e.RDB, s, Group)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "busalarm_queue_lag{stream=%q} %d\nbusalarm_queue_pending{stream=%q} %d\n", s, lag, s, pending)
		}
		if n, err := e.RDB.XLen(r.Context(), DLQStream).Result(); err == nil {
			fmt.Fprintf(w, "# HELP busalarm_dlq_length Entries in the DLQ.\n# TYPE busalarm_dlq_length gauge\nbusalarm_dlq_length %d\n", n)
		}
	})
}
