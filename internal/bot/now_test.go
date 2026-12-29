package bot

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/busapi"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
	"github.com/dkan56-hub/bus-alarm/internal/engine"
)

func TestParseStopNo(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"22173", "22173", true},
		{"22-173", "22173", true}, // 표지판 표기
		{"22173번", "22173", true},
		{"01234", "01234", true}, // 앞자리 0을 지킨다
		{"2217", "2217", false},
		{"221733", "221733", false},
		{"강남역", "강남역", false},
		{"ST100", "ST100", false},
	} {
		if got, ok := parseStopNo(tc.in); got != tc.want || ok != tc.ok {
			t.Errorf("parseStopNo(%q) = %q %v, want %q %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestUntilMidnight(t *testing.T) {
	// UTC로는 아직 전날이지만 서울은 29일 08:30이다.
	if got := untilMidnight(time.Date(2026, 12, 28, 23, 30, 0, 0, time.UTC)); got != 15*time.Hour+30*time.Minute {
		t.Fatalf("untilMidnight = %v", got)
	}
}

// withNow는 가짜 버스 API와 5자리 번호 정류소 22173(노선 146, 360)를 붙인다.
func withNow(t *testing.T, f *fixture) *busapi.Fake {
	t.Helper()
	fake := busapi.NewFake(map[string][]domain.Arrival{"22173": {
		{RouteNo: "146", VehicleID: "V1", RemainingStops: 4, Minutes: 7},
		{RouteNo: "146", VehicleID: "V2", RemainingStops: 9, Minutes: 18},
	}})
	bs := httptest.NewServer(fake)
	t.Cleanup(bs.Close)
	f.bot.Engine = engine.New(engine.DefaultConfig(), f.rdb, f.store, &busapi.Client{BaseURL: bs.URL, HTTP: bs.Client()}, nil)
	f.bot.NowDailyLimit, f.bot.NowMinQuotaPercent = DefaultNowDailyLimit, DefaultNowMinQuotaPercent
	for _, q := range []string{
		`INSERT INTO stops (id, name, next_stop) VALUES ('22173', '강남역10번출구', '역삼역') ON CONFLICT DO NOTHING`,
		`INSERT INTO stop_routes (stop_id, route_no) VALUES ('22173', '146'), ('22173', '360') ON CONFLICT DO NOTHING`,
	} {
		if _, err := f.store.Pool.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	return fake
}

const nowAnswer = "🚌 146번 · 강남역10번출구: 첫차 4정거장 전(약 7분), 다음 차 9정거장 전(약 18분)"

// /new에서 정류소 번호를 보내면 후보 버튼 없이 바로 노선 단계로 간다. 공공 API는 부르지 않는다.
func TestNewByStopNumber(t *testing.T) {
	f := setup(t)
	fake := withNow(t, f)
	f.startPolling(t)
	u := &user{t: t, f: f, chat: 17}
	u.say("/new")
	expect(t, u.say("99999"), "99999번 정류소를 찾지 못했어요")
	m := u.say("22-173") // 틀린 번호 뒤에도 같은 단계에서 다시 받는다
	expect(t, m, "강남역10번출구 → 역삼역 방면 (22173)에서 탈 버스를")
	if !hasButton(m, "route:146") || !hasButton(m, "route:360") {
		t.Fatalf("routes = %+v", m.Buttons)
	}
	expect(t, u.press("route:146"), "어느 요일에")
	if n := fake.Calls("22173"); n != 0 {
		t.Fatalf("bus api calls = %d, want 0", n)
	}
}

func TestNow(t *testing.T) {
	f := setup(t)
	fake := withNow(t, f)
	f.startPolling(t)
	ctx := context.Background()
	date := domain.ServiceDate(time.Now())
	u := &user{t: t, f: f, chat: 18}
	num := func(key string) int { n, _ := f.rdb.Get(ctx, key).Int(); return n }

	expect(t, u.say("/now"), "/now 22173 146")
	expect(t, u.say("/now 99999 146"), "찾지 못했어요")
	m := u.say("/now 22173 999") // 없는 버스 → 노선 버튼
	expect(t, m, "번호가 없어요")
	if !hasButton(m, "route:146") {
		t.Fatalf("routes = %+v", m.Buttons)
	}
	if num(nowUserKey(u.chat, date)) != 0 || num(engine.QuotaKey(date)) != 0 {
		t.Fatal("조회하지 않은 입력이 횟수를 썼다")
	}

	// 처음은 공공 API 1회(하루 한도에 더함), 그다음은 모두 30초 캐시.
	expect(t, u.say("/now 22173 146"), nowAnswer)
	m = u.say("/now 22173")
	expect(t, m, "지금 볼 버스를 골라 주세요")
	expect(t, u.press("route:146"), nowAnswer) // 버튼
	expect(t, u.press("route:146"), nowAnswer) // 다시 눌러 새로 보기
	expect(t, u.say("146"), nowAnswer)         // 번호 입력
	expect(t, u.say("/now 22173 360"), "지금 오고 있는 버스가 없어요")
	if n, q := fake.Calls("22173"), num(engine.QuotaKey(date)); n != 1 || q != 1 {
		t.Fatalf("bus calls = %d, quota = %d, want 1, 1", n, q)
	}
	if a, b := num(nowUserKey(u.chat, date)), num(engine.NowCountKey(date)); a != 5 || b != 5 {
		t.Fatalf("user count = %d, total = %d, want 5, 5", a, b)
	}
	if ttl := f.rdb.TTL(ctx, nowUserKey(u.chat, date)).Val(); ttl <= 0 || ttl > 24*time.Hour {
		t.Fatalf("user count ttl = %v", ttl)
	}
	f.rdb.Del(ctx, "arrivals:22173") // 캐시가 끝나면 다시 부르고 한도에 더한다
	expect(t, u.say("/now 22173 146"), nowAnswer)
	if n, q := fake.Calls("22173"), num(engine.QuotaKey(date)); n != 2 || q != 2 {
		t.Fatalf("after cache expiry: calls = %d, quota = %d, want 2, 2", n, q)
	}

	// /list의 버튼은 하던 /new 대화를 건드리지 않는다.
	if _, err := f.store.CreateReservation(ctx, domain.Reservation{ChatID: u.chat, StopID: "22173", RouteNo: "146",
		Weekdays: domain.Weekdays, Start: 420, End: 480, StopsBefore: 3}); err != nil {
		t.Fatal(err)
	}
	u.say("/new")
	if m = u.say("/list"); !hasButton(m, "now:22173:146") {
		t.Fatalf("list buttons = %+v", m.Buttons)
	}
	expect(t, u.press("now:22173:146"), nowAnswer)
	expect(t, u.say("강남"), "정류소를 골라 주세요")
}

func TestNowLimits(t *testing.T) {
	f := setup(t)
	fake := withNow(t, f)
	f.startPolling(t)
	ctx := context.Background()
	date := domain.ServiceDate(time.Now())
	u := &user{t: t, f: f, chat: 19}

	// 사람당 하루 20번. 다른 사람은 그대로 쓴다.
	f.rdb.Set(ctx, nowUserKey(u.chat, date), 19, time.Hour)
	expect(t, u.say("/now 22173 146"), nowAnswer)
	expect(t, u.say("/now 22173 146"), "하루 20번까지")
	other := &user{t: t, f: f, chat: 20}
	expect(t, other.say("/now 22173 146"), nowAnswer)

	// 한도 1,000에서 남은 호출이 정확히 30%면 되고, 그보다 적으면 캐시가 있어도 멈춘다.
	f.rdb.Set(ctx, engine.QuotaKey(date), 700, time.Hour)
	expect(t, other.say("/now 22173 146"), nowAnswer)
	f.rdb.Set(ctx, engine.QuotaKey(date), 701, time.Hour)
	expect(t, other.say("/now 22173 146"), "잠시 멈췄어요")
	if n, _ := f.rdb.Get(ctx, nowUserKey(other.chat, date)).Int(); n != 2 {
		t.Fatalf("거절이 사용자 횟수를 썼다: %d", n)
	}
	// 예약 알림이 쓰는 조회는 계속된다.
	f.rdb.Del(ctx, "arrivals:22173")
	if a, err := f.bot.Engine.Arrivals(ctx, "22173", date); err != nil || len(a) != 2 || fake.Calls("22173") != 2 {
		t.Fatalf("engine arrivals after /now stopped = %v %v (calls %d)", a, err, fake.Calls("22173"))
	}
}
