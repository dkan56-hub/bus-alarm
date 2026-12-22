package engine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/busapi"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/postgres"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/telegram"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
	"github.com/dkan56-hub/bus-alarm/internal/testenv"
)

// 통합 테스트: 실제 PostgreSQL·Redis(Testcontainers) + 가짜 공공 API·텔레그램(httptest).
// go test -short 이면 건너뛴다.

var env *testenv.Env

func TestMain(m *testing.M) { testenv.Main(m, &env) }

type fixture struct {
	store *postgres.Store
	rdb   *redis.Client
	bus   *busapi.Fake
	tg    *telegram.Fake
	cfg   Config
	busC  *busapi.Client
	tgC   *telegram.Client
}

func setup(t *testing.T) *fixture {
	t.Helper()
	if env == nil {
		t.Skip("integration test (needs Docker)")
	}
	ctx := context.Background()
	store, err := postgres.Open(ctx, env.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if _, err := store.Pool.Exec(ctx, `TRUNCATE deliveries, reservations, users RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	rdb := redis.Connect(env.RedisAddr, 100)
	t.Cleanup(func() { _ = rdb.Close() })
	if err := rdb.FlushAll(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	f := &fixture{store: store, rdb: rdb, bus: busapi.NewFake(nil), tg: &telegram.Fake{Blocked: map[int64]bool{}}}
	bs, ts := httptest.NewServer(f.bus), httptest.NewServer(f.tg)
	t.Cleanup(bs.Close)
	t.Cleanup(ts.Close)
	f.busC = &busapi.Client{BaseURL: bs.URL, HTTP: bs.Client()}
	f.tgC = &telegram.Client{BaseURL: ts.URL, Token: "test", HTTP: ts.Client()}
	f.cfg = DefaultConfig()
	f.cfg.Tick = 200 * time.Millisecond
	f.cfg.PollWorkers, f.cfg.SendWorkers = 4, 8
	f.cfg.RetryBase = 10 * time.Millisecond
	return f
}

// start는 엔진 하나를 띄우고, 종료(SIGTERM과 같은 ctx 취소) 함수를 돌려준다. 종료 함수는 Run이 끝날 때까지 기다린다.
func (f *fixture) start(t *testing.T, name string, mut func(*Config)) (*Engine, func()) {
	t.Helper()
	cfg := f.cfg
	cfg.Consumer = name
	if mut != nil {
		mut(&cfg)
	}
	e := New(cfg, f.rdb, f.store, f.busC, f.tgC)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("engine %s: %v", name, err)
			}
		case <-time.After(30 * time.Second):
			t.Errorf("engine %s: shutdown timeout", name)
		}
	}
	t.Cleanup(stop)
	return e, stop
}

func (f *fixture) reserve(t *testing.T, chat int64, stop, route string, stopsBefore int) domain.Reservation {
	t.Helper()
	r, err := f.store.CreateReservation(context.Background(), domain.Reservation{
		ChatID: chat, StopID: stop, RouteNo: route, StopsBefore: stopsBefore,
		Weekdays: []time.Weekday{0, 1, 2, 3, 4, 5, 6}, Start: 0, End: 24 * 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 이미 감시 중이던 예약으로 둔다(그날 첫 판정을 지난 상태). 첫 판정 규칙은 TestNextBusOnly에서 본다.
	f.rdb.Set(context.Background(), "seen:"+strconv.FormatInt(r.ID, 10)+":"+domain.ServiceDate(time.Now()), "1", time.Hour)
	return r
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
	}
}

func (f *fixture) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := f.store.Pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// 예약 → 스케줄러 → 묶기 → 조회 → 판정 → 발송 → 기록 한 바퀴. 엔진 2대, 중복 발송 없음.
func TestCycleEndToEnd(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	a := f.reserve(t, 1001, "ST100", "146", 3)
	f.reserve(t, 1002, "ST100", "360", 2) // 5정거장 전이라 조건 밖
	f.reserve(t, 1003, "ST200", "146", 1)
	off := f.reserve(t, 1004, "ST100", "146", 3)
	if err := f.store.Deactivate(ctx, off.ID); err != nil {
		t.Fatal(err)
	}
	f.bus.Set("ST100", []domain.Arrival{{RouteNo: "146", VehicleID: "V1", RemainingStops: 2}, {RouteNo: "360", VehicleID: "V9", RemainingStops: 5}})
	f.bus.Set("ST200", []domain.Arrival{{RouteNo: "146", VehicleID: "V7", RemainingStops: 1}})

	e1, _ := f.start(t, "engine-1", nil)
	f.start(t, "engine-2", nil)
	waitFor(t, "2 notifications", func() bool { return len(f.tg.Messages()) >= 2 })
	time.Sleep(500 * time.Millisecond) // 엔진 2대가 여러 번 tick해도 더 나가지 않는지

	msgs := f.tg.Messages()
	if len(msgs) != 2 {
		t.Fatalf("messages = %+v, want 2", msgs)
	}
	chats := map[int64]string{}
	for _, m := range msgs {
		chats[m.ChatID] = m.Text
	}
	if chats[1001] != "🚌 146번이 강남역 2정거장 전이에요." || chats[1003] == "" {
		t.Fatalf("unexpected messages: %+v", msgs)
	}
	// 정류소 2곳 → 공공 API 2번(예약 3건이어도). 같은 분에는 스케줄러가 엔진 2대 중 한 번만 돈다.
	if f.bus.Calls("ST100") != 1 || f.bus.Calls("ST200") != 1 {
		t.Fatalf("bus api calls ST100=%d ST200=%d, want 1 each", f.bus.Calls("ST100"), f.bus.Calls("ST200"))
	}

	// 다음 분: 같은 차량이 더 가까워져도 다시 보내지 않는다. 캐시 만료를 흉내 내려고 캐시를 지운다.
	f.bus.Set("ST100", []domain.Arrival{{RouteNo: "146", VehicleID: "V1", RemainingStops: 1}, {RouteNo: "146", VehicleID: "V2", RemainingStops: 3}})
	f.rdb.Del(ctx, "arrivals:ST100")
	if n, err := e1.ScheduleOnce(ctx, time.Now().Add(time.Minute)); err != nil || n != 2 {
		t.Fatalf("ScheduleOnce next minute = %d, %v", n, err)
	}
	waitFor(t, "new vehicle notification", func() bool { return len(f.tg.Messages()) >= 3 })
	time.Sleep(300 * time.Millisecond)
	if got := len(f.tg.Messages()); got != 3 {
		t.Fatalf("messages = %d, want 3 (V1 again must be deduplicated)", got)
	}
	waitFor(t, "3 delivery rows", func() bool { return f.count(t, `SELECT count(*) FROM deliveries`) == 3 })
	if n := f.count(t, `SELECT count(*) FROM deliveries WHERE reservation_id = $1 AND delay_ms >= 0`, a.ID); n != 2 {
		t.Fatalf("deliveries for reservation %d = %d, want 2 (V1, V2)", a.ID, n)
	}
}

// 종료 신호를 받으면 새로 읽지 않고, 읽은 것은 끝낸다. 남은 것은 다음 엔진이 보낸다. 유실·중복 없음.
func TestShutdownLosesNothing(t *testing.T) {
	f := setup(t)
	const n = 60
	for i := range n {
		f.reserve(t, int64(3000+i), "ST100", "146", 3)
	}
	f.bus.Set("ST100", []domain.Arrival{{RouteNo: "146", VehicleID: "V1", RemainingStops: 1}})
	f.tg.Delay = 30 * time.Millisecond

	_, stop := f.start(t, "engine-1", nil)
	waitFor(t, "first sends", func() bool { return len(f.tg.Messages()) >= 5 })
	stop() // 발송 큐에 아직 남은 작업이 있는 상태에서 종료

	ctx := context.Background()
	lag, pending, err := redis.Backlog(ctx, f.rdb, SendStream, Group)
	if err != nil {
		t.Fatal(err)
	}
	got := len(f.tg.Messages())
	t.Logf("after shutdown: sent=%d lag=%d pending=%d", got, lag, pending)
	if pending != 0 {
		t.Fatalf("pending = %d: read but unfinished jobs were left behind", pending)
	}
	if got+int(lag) != n {
		t.Fatalf("sent %d + unread %d != %d: jobs lost", got, lag, n)
	}
	if got == n {
		t.Log("note: everything was sent before shutdown; shutdown path not exercised with leftovers")
	}

	f.start(t, "engine-2", nil)
	waitFor(t, "all sent after restart", func() bool { return len(f.tg.Messages()) >= n })
	time.Sleep(300 * time.Millisecond)
	seen := map[int64]bool{}
	for _, m := range f.tg.Messages() {
		if seen[m.ChatID] {
			t.Fatalf("duplicate send to chat %d", m.ChatID)
		}
		seen[m.ChatID] = true
	}
	if len(seen) != n {
		t.Fatalf("sent to %d chats, want %d", len(seen), n)
	}
}

// 엔진 2대가 함께 텔레그램 한도(전체 초당 30, 채팅당 초당 1)를 지킨다.
func TestRateLimit(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	add := func(chat int64, i int) {
		err := redis.Add(ctx, f.rdb, SendStream, streamMax, map[string]any{
			"reservationId": "0", "chatId": strconv.FormatInt(chat, 10), "date": "2026-12-22",
			"vehicleId": fmt.Sprint("V", i), "text": "t", "detectedAt": strconv.FormatInt(time.Now().UnixMilli(), 10),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	const many = 60
	for i := range many {
		add(int64(5000+i), i)
	}
	for i := range 3 {
		add(4999, i) // 같은 채팅 3건
	}
	f.start(t, "engine-1", nil)
	f.start(t, "engine-2", nil)
	waitFor(t, "all sent", func() bool { return len(f.tg.Messages()) >= many+3 })

	msgs := f.tg.Messages()
	// 어느 1초 구간에도 31건 이하(34ms 간격 → 최대 30, 경계 포함 여유 1).
	for i := range msgs {
		inWindow := 0
		for j := i; j < len(msgs) && msgs[j].At.Sub(msgs[i].At) < time.Second; j++ {
			inWindow++
		}
		if inWindow > 31 {
			t.Fatalf("%d messages within 1s starting at #%d", inWindow, i)
		}
	}
	var last time.Time
	for _, m := range msgs {
		if m.ChatID != 4999 {
			continue
		}
		if !last.IsZero() && m.At.Sub(last) < 950*time.Millisecond {
			t.Fatalf("same chat sent %s apart", m.At.Sub(last))
		}
		last = m.At
	}
	if span := msgs[len(msgs)-1].At.Sub(msgs[0].At); span < 1900*time.Millisecond {
		t.Fatalf("63 messages took %s; limit is 30/s", span)
	}
}

// 403이면 그 사용자 예약을 멈추고, 계속 실패하면 DLQ로 옮긴다.
func TestBlockedAndDeadLetter(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	blocked := f.reserve(t, 2001, "ST100", "146", 3)
	f.reserve(t, 2001, "ST200", "146", 3)
	f.reserve(t, 2002, "ST100", "146", 3)
	f.tg.Blocked[2001] = true
	f.bus.Set("ST100", []domain.Arrival{{RouteNo: "146", VehicleID: "V1", RemainingStops: 1}})
	f.tg.FailNext = 1000 // 2002도 계속 실패

	e, _ := f.start(t, "engine-1", nil)
	waitFor(t, "DLQ entry", func() bool { return f.rdb.XLen(ctx, DLQStream).Val() == 1 })
	waitFor(t, "blocked user paused", func() bool { return e.Metrics.Blocked.Load() == 1 })

	if n := f.count(t, `SELECT count(*) FROM reservations r JOIN users u ON u.id = r.user_id
		WHERE u.chat_id = 2001 AND NOT r.active AND r.paused_reason = 'blocked'`); n != 2 {
		t.Fatalf("paused reservations of blocked user = %d, want 2", n)
	}
	if r, _ := f.store.Reservation(ctx, blocked.ID); r.Active {
		t.Fatal("blocked reservation still active")
	}
	if n := f.count(t, `SELECT count(*) FROM reservations WHERE active`); n != 1 {
		t.Fatalf("active reservations = %d, want 1 (chat 2002)", n)
	}
	dlq := f.rdb.XRange(ctx, DLQStream, "-", "+").Val()
	if dlq[0].Values["chatId"] != "2002" || dlq[0].Values["error"] == "" {
		t.Fatalf("dlq entry = %+v", dlq[0].Values)
	}
	if len(f.tg.Messages()) != 0 {
		t.Fatal("nothing should have been delivered")
	}
	// 403은 발송 기록에 결과 blocked, 지연 없음, 남은 정류장과 함께 남는다(관리 페이지 발송 기록).
	if n := f.count(t, `SELECT count(*) FROM deliveries WHERE reservation_id = $1 AND result = 'blocked'
		AND delay_ms IS NULL AND remaining_stops = 1`, blocked.ID); n != 1 {
		t.Fatalf("blocked delivery rows = %d, want 1", n)
	}
	if n := f.rdb.ZCard(ctx, EnginesKey).Val(); n != 1 {
		t.Fatalf("engine heartbeats = %d, want 1", n)
	}
}

// 하루 호출 한도를 넘으면 조회를 건너뛰고 지표에 남긴다.
func TestDailyLimitSkips(t *testing.T) {
	f := setup(t)
	f.reserve(t, 6001, "ST100", "146", 3)
	f.reserve(t, 6002, "ST200", "146", 3)
	e, _ := f.start(t, "engine-1", func(c *Config) { c.DailyLimit = 1 })
	waitFor(t, "one skipped poll", func() bool { return e.Metrics.BusSkipped.Load() == 1 })
	if calls := e.Metrics.BusCalls.Load(); calls != 1 {
		t.Fatalf("bus calls = %d, want 1", calls)
	}
	if got := f.bus.Calls("ST100") + f.bus.Calls("ST200"); got != 1 {
		t.Fatalf("fake api saw %d calls, want 1", got)
	}
}

func TestMetricsEndpoint(t *testing.T) {
	f := setup(t)
	e, _ := f.start(t, "engine-1", nil)
	rec := httptest.NewRecorder()
	waitFor(t, "groups", func() bool {
		rec = httptest.NewRecorder()
		e.MetricsHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
		return strings.Contains(rec.Body.String(), `busalarm_queue_lag{stream="send"} 0`)
	})
	for _, want := range []string{"busalarm_busapi_calls_total 0", "busalarm_send_delay_seconds_count 0", "busalarm_dlq_length 0"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("metrics missing %q:\n%s", want, rec.Body.String())
		}
	}
}

// 예약 하나는 하루 3번까지만 알린다. /pause 한 사용자는 그날 스케줄에서 빠진다.
func TestDailyCapAndPause(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.reserve(t, 7001, "ST100", "146", 5)
	f.reserve(t, 7002, "ST100", "146", 5)
	if err := f.store.PauseOn(ctx, 7002, domain.ServiceDate(time.Now())); err != nil {
		t.Fatal(err)
	}
	var many []domain.Arrival
	for i := range 5 {
		many = append(many, domain.Arrival{RouteNo: "146", VehicleID: fmt.Sprint("V", i), RemainingStops: i})
	}
	f.bus.Set("ST100", many)
	e, _ := f.start(t, "engine-1", nil)
	waitFor(t, "3 sends", func() bool { return len(f.tg.Messages()) >= 3 })
	waitFor(t, "cap metric", func() bool { return e.Metrics.DailyCapped.Load() >= 1 })
	time.Sleep(300 * time.Millisecond)
	for _, m := range f.tg.Messages() {
		if m.ChatID != 7001 {
			t.Fatalf("paused chat got a message: %+v", m)
		}
	}
	if got := len(f.tg.Messages()); got != 3 {
		t.Fatalf("messages = %d, want 3 (daily cap)", got)
	}
}

// seoulServer는 서울 버스 API 흉내다. 노선 목록·경유 정류소는 testdata 픽스처, 도착 조회는 headerCd를 고른다.
func seoulServer(t *testing.T, arrivalCode string, calls *atomic.Int64) *busapi.Seoul {
	t.Helper()
	read := func(name string) []byte {
		b, err := os.ReadFile("../adapters/busapi/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/busRouteInfo/getBusRouteList":
			_, _ = w.Write(read("getBusRouteList.xml"))
		case "/busRouteInfo/getStaionByRoute":
			_, _ = w.Write(read("getStaionByRoute.xml"))
		case "/stationinfo/getStationByUid":
			calls.Add(1)
			fmt.Fprintf(w, `<ServiceResult><msgHeader><headerCd>%s</headerCd></msgHeader><msgBody/></ServiceResult>`, arrivalCode)
		}
	}))
	t.Cleanup(srv.Close)
	return &busapi.Seoul{BaseURL: srv.URL, Key: "k", HTTP: srv.Client()}
}

// 공공 API가 한도 초과(headerCd 8)라고 답하면 그날 남은 호출을 멈춘다.
func TestQuotaExceededStopsDay(t *testing.T) {
	f := setup(t)
	f.reserve(t, 8001, "ST100", "146", 3)
	f.reserve(t, 8002, "ST200", "146", 3)
	var calls atomic.Int64
	cfg := f.cfg
	cfg.Consumer = "engine-1"
	cfg.PollWorkers = 1 // 정류소 2곳을 차례로: 첫 호출이 한도 초과 → 두 번째는 호출 없이 건너뜀
	e := New(cfg, f.rdb, f.store, seoulServer(t, "8", &calls), f.tgC)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()
	waitFor(t, "quota error and skip", func() bool { return e.Metrics.BusQuotaErrors.Load() == 1 && e.Metrics.BusSkipped.Load() == 1 })
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("api calls = %d, want 1 (rest of the day skipped)", calls.Load())
	}
	// 관리 대시보드의 공공 API 호출·오류 카운터도 오른다.
	for _, name := range []string{StatBusCall, StatBusError} {
		if keys := f.rdb.Keys(context.Background(), "stat:"+name+":*").Val(); len(keys) == 0 {
			t.Errorf("dashboard counter %s not incremented", name)
		}
	}
}

// 정류소 마스터 동기화: 노선별 경유 정류소를 넣고, 다음 정류소로 방향을 구분하고, 번호 없는 정류소는 뺀다.
func TestSyncStops(t *testing.T) {
	f := setup(t)
	var calls atomic.Int64
	e := New(f.cfg, f.rdb, f.store, f.busC, f.tgC)
	e.Stops = seoulServer(t, "0", &calls)
	ctx := context.Background()
	for range 2 { // 두 번 돌려도 같은 결과(멱등)
		if err := e.SyncStops(ctx); err != nil {
			t.Fatal(err)
		}
	}
	stops, err := f.store.SearchStops(ctx, "강남역", 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range stops {
		got = append(got, s.ID+"|"+s.Name+"|"+s.Next)
	}
	if !slices.Contains(got, "23813|강남역|강남역10번출구") || !slices.Contains(got, "22173|강남역10번출구|") {
		t.Fatalf("stops = %v", got)
	}
	routes, _ := f.store.RoutesAt(ctx, "23813")
	if !slices.Equal(routes, []string{"146", "640"}) {
		t.Fatalf("routes at 23813 = %v", routes)
	}
	if n := f.count(t, `SELECT count(*) FROM stops WHERE id = '0'`); n != 0 {
		t.Fatal("stop without number must be skipped")
	}
	// 동기화한 정류소로 예약할 수 있다.
	f.reserve(t, 9001, "23813", "640", 3)
}

// 하루 호출 예산이 노선 수보다 작으면 안 한 노선 → 오래된 노선 순으로 나눠서 돈다.
func TestSyncStopsBudgetRotates(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.store.Pool.Exec(ctx, `TRUNCATE route_sync`); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	cfg := f.cfg
	cfg.SyncDailyCalls = busapi.RouteListCalls + 1 // 노선 목록 + 노선 1개
	e := New(cfg, f.rdb, f.store, f.busC, f.tgC)
	e.Stops = seoulServer(t, "0", &calls)
	var order []string
	for range 3 {
		if err := e.SyncStops(ctx); err != nil {
			t.Fatal(err)
		}
		var id string
		if err := f.store.Pool.QueryRow(ctx, `SELECT bus_route_id FROM route_sync ORDER BY synced_at DESC LIMIT 1`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		order = append(order, id)
	}
	if !slices.Equal(order, []string{"100100022", "100100097", "100100022"}) {
		t.Fatalf("sync order = %v", order)
	}
}

// 다음 버스 기준: 예약을 처음 볼 때 이미 조건 안에 있던 차량(V1)은 알리지 않고,
// 조건 밖에 있다가 들어온 차량(V2)부터 알린다. 문구에 남은 정거장 수와 도착 예정 시간.
func TestNextBusOnly(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	r := f.reserve(t, 9101, "ST100", "146", 3)
	f.rdb.Del(ctx, "seen:"+strconv.FormatInt(r.ID, 10)+":"+domain.ServiceDate(time.Now())) // 방금 등록한 예약
	f.bus.Set("ST100", []domain.Arrival{
		{RouteNo: "146", VehicleID: "V1", RemainingStops: 2, Minutes: 3},
		{RouteNo: "146", VehicleID: "V2", RemainingStops: 6, Minutes: 12},
	})
	e, _ := f.start(t, "engine-1", nil)
	waitFor(t, "first look", func() bool { return e.Metrics.FirstLookSkipped.Load() == 1 })
	time.Sleep(300 * time.Millisecond)
	if n := len(f.tg.Messages()); n != 0 {
		t.Fatalf("first look sent %d messages, want 0 (V1 was already within range)", n)
	}

	// 다음 분: V1은 더 가까워지고 V2가 조건 안으로 들어온다.
	f.bus.Set("ST100", []domain.Arrival{
		{RouteNo: "146", VehicleID: "V1", RemainingStops: 1, Minutes: 1},
		{RouteNo: "146", VehicleID: "V2", RemainingStops: 3, Minutes: 7},
	})
	f.rdb.Del(ctx, "arrivals:ST100")
	if n, err := e.ScheduleOnce(ctx, time.Now().Add(time.Minute)); err != nil || n != 1 {
		t.Fatalf("ScheduleOnce next minute = %d, %v", n, err)
	}
	waitFor(t, "V2 alert", func() bool { return len(f.tg.Messages()) >= 1 })
	time.Sleep(300 * time.Millisecond)
	msgs := f.tg.Messages()
	if len(msgs) != 1 || msgs[0].Text != "🚌 146번이 강남역 3정거장 전이에요(약 7분)." {
		t.Fatalf("messages = %+v, want only V2", msgs)
	}
}
