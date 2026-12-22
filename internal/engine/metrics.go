package engine

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
)

// Metrics는 이 엔진 프로세스의 누적 값이다. /metrics 에 Prometheus 텍스트 형식으로 낸다.
// 큐 길이는 Redis에서 읽으므로 엔진이 여러 대여도 같은 값이다.
type Metrics struct {
	BusCalls, BusSkipped, BusErrors, CacheHits atomic.Int64
	Sent, DeadLettered, Blocked, DailyCapped   atomic.Int64
	delaySumMs, delayCount                     atomic.Int64
}

func (m *Metrics) observeSent(d time.Duration) {
	m.Sent.Add(1)
	m.delaySumMs.Add(d.Milliseconds())
	m.delayCount.Add(1)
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
		counter("busalarm_busapi_errors_total", "Failed public bus API calls.", m.BusErrors.Load())
		counter("busalarm_busapi_cache_hits_total", "Polls served from the arrivals cache.", m.CacheHits.Load())
		counter("busalarm_sent_total", "Notifications delivered to Telegram.", m.Sent.Load())
		counter("busalarm_dead_lettered_total", "Notifications moved to the DLQ.", m.DeadLettered.Load())
		counter("busalarm_daily_capped_total", "Alerts not sent because the reservation hit its daily cap.", m.DailyCapped.Load())
		counter("busalarm_blocked_total", "Sends rejected with 403 (user paused).", m.Blocked.Load())
		fmt.Fprintf(w, "# HELP busalarm_send_delay_seconds Detection to Telegram response.\n# TYPE busalarm_send_delay_seconds summary\n")
		fmt.Fprintf(w, "busalarm_send_delay_seconds_sum %.3f\nbusalarm_send_delay_seconds_count %d\n",
			float64(m.delaySumMs.Load())/1000, m.delayCount.Load())

		fmt.Fprintf(w, "# HELP busalarm_queue_lag Entries not yet read by the engine group.\n# TYPE busalarm_queue_lag gauge\n")
		fmt.Fprintf(w, "# HELP busalarm_queue_pending Entries read but not acknowledged.\n# TYPE busalarm_queue_pending gauge\n")
		for _, s := range []string{PollStream, SendStream} {
			lag, pending, err := redis.Backlog(r.Context(), e.RDB, s, group)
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
