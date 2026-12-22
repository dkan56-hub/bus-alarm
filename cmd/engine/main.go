// 알림 엔진 실행 단위: 스케줄러 + 조회 워커 + 발송 워커. 여러 대 띄워도 된다.
package main

import (
	"context"
	"errors"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/busapi"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/postgres"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/telegram"
	"github.com/dkan56-hub/bus-alarm/internal/config"
	"github.com/dkan56-hub/bus-alarm/internal/engine"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	cfg := engine.DefaultConfig()
	host, _ := os.Hostname()
	cfg.Consumer = config.Str("ENGINE_NAME", host)
	cfg.Tick = config.Dur("SCHEDULE_TICK", cfg.Tick)
	cfg.PollWorkers = config.Int("POLL_WORKERS", cfg.PollWorkers)
	cfg.SendWorkers = config.Int("SEND_WORKERS", cfg.SendWorkers)
	cfg.DailyLimit = int64(config.Int("BUS_API_DAILY_LIMIT", int(cfg.DailyLimit)))
	cfg.CacheTTL = config.Dur("BUS_API_CACHE_TTL", cfg.CacheTTL)
	cfg.SyncDailyCalls = config.Int("BUS_SYNC_DAILY_CALLS", cfg.SyncDailyCalls)

	store, err := postgres.Open(ctx, config.Must("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()
	rdb := redis.Connect(config.Str("REDIS_ADDR", "localhost:6379"), cfg.PollWorkers+cfg.SendWorkers+10)
	defer rdb.Close()
	httpc := &http.Client{Timeout: 10 * time.Second}
	// BUS_API_MODE: fake(가짜 서버 BUS_API_URL, 시드 정류소) | seoul(서울 버스정보 Open API, BUS_API_KEY, 정류소 하루 1회 동기화)
	var bus engine.Bus
	var seoul *busapi.Seoul
	switch mode := config.Str("BUS_API_MODE", "fake"); mode {
	case "fake":
		bus = &busapi.Client{BaseURL: config.Must("BUS_API_URL"), HTTP: httpc}
	case "seoul":
		seoul = &busapi.Seoul{BaseURL: config.Str("BUS_SEOUL_URL", busapi.SeoulURL), Key: config.Must("BUS_API_KEY"), HTTP: httpc}
		bus = seoul
	default:
		log.Fatalf("BUS_API_MODE는 fake|seoul: %q", mode)
	}
	e := engine.New(cfg, rdb, store, bus,
		&telegram.Client{BaseURL: config.Str("TELEGRAM_API_URL", "https://api.telegram.org"), Token: config.Must("TELEGRAM_BOT_TOKEN"), HTTP: httpc})
	e.Stops = seoul

	mux := http.NewServeMux()
	mux.Handle("GET /metrics", e.MetricsHandler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	ms := &http.Server{Addr: config.Str("METRICS_ADDR", ":9090"), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := ms.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("metrics server", "err", err)
		}
	}()

	slog.Info("engine started", "name", cfg.Consumer, "tick", cfg.Tick)
	if err := e.Run(ctx); err != nil {
		log.Fatal(err)
	}
	_ = ms.Close()
}
