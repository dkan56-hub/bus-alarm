// Package redis는 엔진이 쓰는 Redis 기능을 모은다: Streams 작업 큐 소비, 잠금, 멱등 발송 등록,
// 호출 한도 카운터, 발송 속도 제한.
package redis

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

type Client = goredis.Client
type Message = goredis.XMessage
type Z = goredis.Z
type ZRangeArgs = goredis.ZRangeArgs
type XAddArgs = goredis.XAddArgs

// NewScript는 Lua 스크립트다(EVALSHA, 없으면 EVAL).
func NewScript(src string) *goredis.Script { return goredis.NewScript(src) }

// Nil은 키가 없을 때의 오류다.
var Nil = goredis.Nil

const callTimeout = 3 * time.Second

func Connect(addr string, poolSize int) *Client {
	return goredis.NewClient(&goredis.Options{
		Addr: addr, PoolSize: poolSize,
		// 블로킹 읽기(Block 1초)보다 길어야 한다.
		ReadTimeout: callTimeout, WriteTimeout: callTimeout,
	})
}

// Consumer는 스트림 하나를 소비 그룹으로 읽는다. 읽기 루프 1개가 채널의 빈 자리만큼 읽어 넣고,
// 처리기 Workers개가 채널에서 꺼내 Handle을 부른다. Handle이 nil을 돌려주면 ACK한다.
// 오류를 돌려주면 ACK하지 않고 PEL에 남겨 ClaimIdle 뒤에 다시 처리한다.
type Consumer struct {
	RDB       *Client
	Stream    string
	Group     string
	Name      string        // 소비자 이름(보통 호스트 이름)
	Workers   int           // 처리기 수
	ClaimIdle time.Duration // 이만큼 ACK 안 된 메시지는 다른 소비자가 가져간다(죽은 워커 대비)
	Handle    func(context.Context, Message) error
}

func (c *Consumer) EnsureGroup(ctx context.Context) error {
	err := c.RDB.XGroupCreateMkStream(ctx, c.Stream, c.Group, "0").Err()
	if err != nil && !strings.HasPrefix(err.Error(), "BUSYGROUP") {
		return err
	}
	return nil
}

// Run은 ctx가 취소될 때까지 읽는다. 취소되면 새 읽기를 멈추고, 채널에 남은 것과 처리 중인 것을
// 모두 끝낸 뒤 돌아온다. 처리기에는 취소되지 않는 문맥을 넘겨 처리 도중 끊기지 않게 한다.
func (c *Consumer) Run(ctx context.Context) error {
	if err := c.EnsureGroup(ctx); err != nil {
		return err
	}
	jobs := make(chan Message, c.Workers)
	var wg sync.WaitGroup
	work := context.WithoutCancel(ctx)
	for range c.Workers {
		wg.Go(func() {
			for m := range jobs {
				c.process(work, m)
			}
		})
	}
	var lastClaim time.Time
	for ctx.Err() == nil {
		var msgs []Message
		if c.ClaimIdle > 0 && time.Since(lastClaim) > c.ClaimIdle/2 {
			lastClaim = time.Now()
			msgs = c.claim(cap(jobs))
		}
		if len(msgs) == 0 {
			// 채널이 가득 차 있으면 1건만 읽고 자리가 날 때까지 기다린다.
			msgs = c.read(max(1, cap(jobs)-len(jobs)))
		}
		for _, m := range msgs {
			jobs <- m
		}
	}
	close(jobs)
	wg.Wait()
	return nil
}

func (c *Consumer) process(ctx context.Context, m Message) {
	if err := c.Handle(ctx, m); err != nil {
		slog.Error("job failed, left pending", "stream", c.Stream, "id", m.ID, "err", err)
		return
	}
	if err := c.RDB.XAck(ctx, c.Stream, c.Group, m.ID).Err(); err != nil {
		slog.Error("ack", "stream", c.Stream, "id", m.ID, "err", err)
	}
}

func (c *Consumer) read(count int) []Message {
	// 읽기에는 취소 문맥을 넘기지 않는다. 읽는 도중 연결을 끊으면 이미 배달된 메시지가 처리 없이 PEL에 남는다.
	res, err := c.RDB.XReadGroup(context.Background(), &goredis.XReadGroupArgs{
		Group: c.Group, Consumer: c.Name, Streams: []string{c.Stream, ">"},
		Count: int64(count), Block: time.Second,
	}).Result()
	if errors.Is(err, goredis.Nil) {
		return nil
	}
	if err != nil {
		slog.Error("xreadgroup", "stream", c.Stream, "err", err)
		time.Sleep(time.Second)
		return nil
	}
	return res[0].Messages
}

func (c *Consumer) claim(count int) []Message {
	msgs, _, err := c.RDB.XAutoClaim(context.Background(), &goredis.XAutoClaimArgs{
		Stream: c.Stream, Group: c.Group, Consumer: c.Name,
		MinIdle: c.ClaimIdle, Start: "0", Count: int64(count),
	}).Result()
	if err != nil {
		slog.Error("xautoclaim", "stream", c.Stream, "err", err)
	}
	return msgs
}

// Add는 스트림에 넣는다. 스트림은 대략 maxLen까지만 보관한다(처리된 기록이 끝없이 쌓이지 않게).
func Add(ctx context.Context, rdb *Client, stream string, maxLen int64, values map[string]any) error {
	return rdb.XAdd(ctx, &goredis.XAddArgs{Stream: stream, MaxLen: maxLen, Approx: true, Values: values}).Err()
}

// Backlog는 그룹이 아직 읽지 않은 수(lag)와 읽었지만 ACK 안 한 수(pending)다. 지표용.
func Backlog(ctx context.Context, rdb *Client, stream, group string) (lag, pending int64, err error) {
	groups, err := rdb.XInfoGroups(ctx, stream).Result()
	if err != nil {
		return 0, 0, err
	}
	for _, g := range groups {
		if g.Name == group {
			return g.Lag, g.Pending, nil
		}
	}
	return 0, 0, nil
}

// TryLock은 key를 ttl 동안 잡는다. 여러 엔진 중 한 대만 같은 일을 하게 한다.
func TryLock(ctx context.Context, rdb *Client, key, owner string, ttl time.Duration) (bool, error) {
	return rdb.SetNX(ctx, key, owner, ttl).Result()
}

// enqueueOnce: 하루 상한(KEYS[3] < ARGV[3]) 안이고 멱등 키(KEYS[1])를 처음 잡았을 때만 발송 큐(KEYS[2])에 넣는다.
// 한 번에 해야 "키는 잡았는데 큐에 못 넣어 알림이 사라지는" 경우가 없다.
// 돌려주는 값: 1 넣음, 0 이미 보냄, 2 하루 상한.
var enqueueOnce = goredis.NewScript(`
if tonumber(redis.call('GET', KEYS[3]) or '0') >= tonumber(ARGV[3]) then return 2 end
if redis.call('SET', KEYS[1], '1', 'NX', 'EX', ARGV[1]) then
  redis.call('INCR', KEYS[3])
  redis.call('EXPIRE', KEYS[3], ARGV[1])
  redis.call('XADD', KEYS[2], 'MAXLEN', '~', ARGV[2], '*', unpack(ARGV, 4))
  return 1
end
return 0`)

// Enqueue 결과.
const (
	Enqueued    = 1
	AlreadySent = 0
	DailyCapped = 2
)

// EnqueueOnce는 key가 없고 capKey 카운터가 dailyCap 미만일 때만 stream에 values를 넣는다.
func EnqueueOnce(ctx context.Context, rdb *Client, key, capKey string, dailyCap int, ttl time.Duration, stream string, maxLen int64, values map[string]string) (int, error) {
	args := []any{int(ttl.Seconds()), maxLen, dailyCap}
	for k, v := range values {
		args = append(args, k, v)
	}
	return enqueueOnce.Run(ctx, rdb, []string{key, stream, capKey}, args...).Int()
}

// TakeQuota는 key(하루 단위)의 사용량을 1 늘리고, limit 안이면 true다.
func TakeQuota(ctx context.Context, rdb *Client, key string, limit int64, ttl time.Duration) (bool, int64, error) {
	pipe := rdb.TxPipeline()
	incr := pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		return false, 0, err
	}
	return incr.Val() <= limit, incr.Val(), nil
}

// rateScript: 같은 채팅은 ARGV[1]ms에 1건(KEYS[1]), 전체는 ARGV[2]ms 간격으로 1건(KEYS[2]).
// 간격 방식이라 어느 1초 구간을 잘라도 전체 한도를 넘지 않는다. 통과하면 0, 아니면 기다릴 밀리초.
var rateScript = goredis.NewScript(`
local wait = redis.call('PTTL', KEYS[1])
if wait > 0 then return wait end
wait = redis.call('PTTL', KEYS[2])
if wait > 0 then return wait end
redis.call('SET', KEYS[1], '1', 'PX', ARGV[1])
redis.call('SET', KEYS[2], '1', 'PX', ARGV[2])
return 0`)

// RateLimiter는 여러 엔진이 함께 지키는 텔레그램 발송 한도다(Redis 기준).
type RateLimiter struct {
	RDB       *Client
	PerSecond int           // 전체 초당
	PerChat   time.Duration // 같은 채팅 최소 간격
}

// Wait는 chat으로 1건 보낼 차례가 될 때까지 기다린다.
func (l *RateLimiter) Wait(ctx context.Context, chat string) error {
	gapMs := (1000 + l.PerSecond - 1) / l.PerSecond // 올림: 30/s → 34ms 간격
	for {
		wait, err := rateScript.Run(ctx, l.RDB, []string{"rl:chat:" + chat, "rl:global"},
			l.PerChat.Milliseconds(), gapMs).Int64()
		if err != nil {
			return err
		}
		if wait <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(wait) * time.Millisecond):
		}
	}
}
