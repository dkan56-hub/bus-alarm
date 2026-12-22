// 알림 API 실행 단위: 헬스 체크와 예약 내부 API.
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

	"github.com/dkan56-hub/bus-alarm/internal/adapters/postgres"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/api"
	"github.com/dkan56-hub/bus-alarm/internal/config"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	store, err := postgres.Open(ctx, config.Must("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()
	rdb := redis.Connect(config.Str("REDIS_ADDR", "localhost:6379"), 10)
	defer rdb.Close()

	srv := &http.Server{
		Addr:              config.Str("API_ADDR", ":8080"),
		Handler:           (&api.Server{Store: store, RDB: rdb, Token: config.Must("INTERNAL_API_TOKEN")}).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	slog.Info("api listening", "addr", srv.Addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
