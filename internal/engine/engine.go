// Package engine은 알림 엔진이다.
//
//	스케줄러(1분, 잠금 1대) → 정류소별 묶기 → 조회 큐(poll) → 조회 워커(정류소당 1회 호출, 캐시, 하루 한도)
//	→ 도착 판정(멱등 키) → 발송 큐(send) → 발송 워커(속도 제한, 재시도, DLQ, 403 일시 중지) → 발송 기록
package engine

import (
	"context"
	"log/slog"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/busapi"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/postgres"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/telegram"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
)

// Redis 키·스트림 이름.
const (
	PollStream = "poll"
	SendStream = "send"
	DLQStream  = "send:dlq"
	Group      = "engine"
	streamMax  = 100_000
	sentTTL    = 24 * time.Hour
	// HeartbeatEvery 간격으로 EnginesKey에 남긴다. 관리 API는 3배 넘게 소식 없는 엔진을 빼고 센다.
	HeartbeatEvery = 10 * time.Second
)

type Config struct {
	Consumer     string        // Redis 소비자 이름(호스트 이름)
	Tick         time.Duration // 스케줄러 주기
	PollWorkers  int           // 조회 처리기 수
	SendWorkers  int           // 발송 처리기 수
	CacheTTL     time.Duration // 정류소 조회 결과 캐시
	DailyLimit   int64         // 공공 API 하루 호출 한도
	SendPerSec   int           // 텔레그램 전체 초당 발송
	PerChat      time.Duration // 같은 채팅 최소 간격
	SendAttempts int           // 발송 시도 횟수(넘으면 DLQ)
	RetryBase    time.Duration // 재시도 간격 시작값(시도마다 2배)
	ClaimIdle    time.Duration // ACK 안 된 작업을 다른 워커가 가져가기까지
	MaxPerDay    int           // 예약 하나의 하루 알림 상한
	// SyncDailyCalls는 정류소 동기화의 하루 호출 예산이다(노선정보조회 개발계정 한도 1,000에서 여유를 뺀 값).
	SyncDailyCalls int
}

func DefaultConfig() Config {
	return Config{
		Consumer: "engine", Tick: time.Minute, PollWorkers: 16, SendWorkers: 32,
		CacheTTL: 30 * time.Second, DailyLimit: 1000,
		SendPerSec: 30, PerChat: time.Second, SendAttempts: 4, RetryBase: 500 * time.Millisecond,
		ClaimIdle: time.Minute, MaxPerDay: domain.MaxAlertsPerDay, SyncDailyCalls: 900,
	}
}

// Bus는 정류소 하나의 도착 예정 버스를 주는 공공 API다(busapi.Client 가짜, busapi.Seoul 실제).
type Bus interface {
	Arrivals(ctx context.Context, stopID string) ([]domain.Arrival, error)
}

type Engine struct {
	Cfg   Config
	RDB   *redis.Client
	Store *postgres.Store
	Bus   Bus
	// Stops는 정류소 마스터 원본이다. nil이면 동기화하지 않는다(fake 모드: 시드 사용).
	Stops   *busapi.Seoul
	TG      *telegram.Client
	Metrics *Metrics
	limiter *redis.RateLimiter
}

func New(cfg Config, rdb *redis.Client, store *postgres.Store, bus Bus, tg *telegram.Client) *Engine {
	return &Engine{
		Cfg: cfg, RDB: rdb, Store: store, Bus: bus, TG: tg, Metrics: &Metrics{},
		limiter: &redis.RateLimiter{RDB: rdb, PerSecond: cfg.SendPerSec, PerChat: cfg.PerChat},
	}
}

func (e *Engine) consumer(stream string, workers int, h func(context.Context, redis.Message) error) *redis.Consumer {
	return &redis.Consumer{
		RDB: e.RDB, Stream: stream, Group: Group, Name: e.Cfg.Consumer,
		Workers: workers, ClaimIdle: e.Cfg.ClaimIdle, Handle: h,
	}
}

// Run은 ctx가 취소될 때까지 엔진을 돌린다. 종료 순서(작업 유실 방지):
// 스케줄러 중지 → 조회 큐 읽기 중지·남은 조회 완료(발송 큐에 넣는 것까지) → 발송 큐 읽기 중지·남은 발송 완료.
func (e *Engine) Run(ctx context.Context) error {
	poll := e.consumer(PollStream, e.Cfg.PollWorkers, e.handlePoll)
	send := e.consumer(SendStream, e.Cfg.SendWorkers, e.handleSend)
	for _, c := range []*redis.Consumer{poll, send} {
		if err := c.EnsureGroup(ctx); err != nil {
			return err
		}
	}
	sendCtx, stopSend := context.WithCancel(context.WithoutCancel(ctx))
	defer stopSend()
	sendDone := make(chan error, 1)
	go func() { sendDone <- send.Run(sendCtx) }()

	go e.heartbeat(ctx, HeartbeatEvery)
	go e.stopSyncLoop(ctx) // 멱등 upsert라 종료 시 기다리지 않는다
	schedDone := make(chan struct{})
	go func() { defer close(schedDone); e.scheduleLoop(ctx) }()
	pollErr := poll.Run(ctx) // ctx 취소 후 남은 조회까지 끝내고 돌아온다
	<-schedDone
	slog.Info("shutdown: poll drained, draining send queue")
	stopSend()
	sendErr := <-sendDone
	slog.Info("shutdown: done")
	if pollErr != nil {
		return pollErr
	}
	return sendErr
}
