// 알림 API 실행 단위: 헬스 체크, 예약 내부 API, 텔레그램 봇 대화, 운영자 관리 페이지(/admin/).
//
// TELEGRAM_UPDATES로 봇 업데이트 수신 방식을 고른다:
//
//	polling  long polling(getUpdates). 로컬·개발용, 공개 URL 불필요. API는 1대만.
//	webhook  운영용. POST /telegram/webhook 으로 받는다. TELEGRAM_WEBHOOK_SECRET 필요,
//	         TELEGRAM_WEBHOOK_URL이 있으면 시작할 때 setWebhook을 부른다.
//	off      봇 없음(기본).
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
	"github.com/dkan56-hub/bus-alarm/internal/adapters/telegram"
	"github.com/dkan56-hub/bus-alarm/internal/admin"
	"github.com/dkan56-hub/bus-alarm/internal/api"
	"github.com/dkan56-hub/bus-alarm/internal/bot"
	"github.com/dkan56-hub/bus-alarm/internal/config"
	"github.com/dkan56-hub/bus-alarm/internal/engine"
)

const pollWait = 25 * time.Second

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

	mux := http.NewServeMux()
	mux.Handle("/", (&api.Server{Store: store, RDB: rdb, Token: config.Must("INTERNAL_API_TOKEN")}).Handler())

	// 관리 페이지(/admin/). GitHub OAuth 설정이나 로컬 개발 모드(ADMIN_DEV_NOAUTH=1, APP_ENV=local)가 있을 때만 켠다.
	auth, err := admin.AuthFromEnv(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	if auth != nil {
		mux.Handle("/admin/", (&admin.Server{
			Store: store, RDB: rdb, Auth: auth, Env: config.Str("APP_ENV", ""),
			DailyLimit: int64(config.Int("BUS_API_DAILY_LIMIT", 1000)),
			StaticDir:  config.Str("ADMIN_STATIC_DIR", ""),
		}).Handler())
		slog.Info("admin page enabled", "devNoAuth", auth.DevNoAuth)
	}

	switch mode := config.Str("TELEGRAM_UPDATES", "off"); mode {
	case "off":
	case "polling", "webhook":
		// 「지금 보기」(/now)는 엔진의 조회 코드(정류소 캐시, 하루 한도 카운터)를 그대로 쓴다. 엔진을 돌리지는 않는다.
		bus, _ := engine.BusFromEnv(&http.Client{Timeout: 10 * time.Second})
		b := &bot.Bot{Store: store, RDB: rdb,
			Engine:             engine.New(engine.ConfigFromEnv(), rdb, store, bus, nil),
			NowDailyLimit:      config.Int("NOW_DAILY_LIMIT", bot.DefaultNowDailyLimit),
			NowMinQuotaPercent: config.Int("NOW_MIN_QUOTA_PERCENT", bot.DefaultNowMinQuotaPercent),
			TG: &telegram.Client{
				BaseURL: config.Str("TELEGRAM_API_URL", "https://api.telegram.org"),
				Token:   config.Must("TELEGRAM_BOT_TOKEN"),
				HTTP:    &http.Client{Timeout: pollWait + 15*time.Second}, // long polling 대기보다 길게
			}}
		if mode == "polling" {
			go b.Poll(ctx, pollWait)
			break
		}
		secret := config.Must("TELEGRAM_WEBHOOK_SECRET")
		mux.Handle("POST /telegram/webhook", b.Webhook(secret))
		if u := config.Str("TELEGRAM_WEBHOOK_URL", ""); u != "" {
			if err := b.TG.SetWebhook(ctx, u, secret); err != nil {
				log.Fatalf("setWebhook: %v", err)
			}
			slog.Info("bot: webhook registered")
		}
	default:
		log.Fatalf("TELEGRAM_UPDATES는 polling|webhook|off: %q", mode)
	}

	srv := &http.Server{Addr: config.Str("API_ADDR", ":8080"), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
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
