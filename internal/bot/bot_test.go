package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/busapi"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/postgres"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/telegram"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
	"github.com/dkan56-hub/bus-alarm/internal/engine"
	"github.com/dkan56-hub/bus-alarm/internal/testenv"
)

// 통합 테스트: 가짜 텔레그램에 사용자 입력(업데이트)을 넣고, 봇이 long polling으로 받아 답하는 대화를 재현한다.

var env *testenv.Env

func TestMain(m *testing.M) { testenv.Main(m, &env) }

type fixture struct {
	store *postgres.Store
	rdb   *redis.Client
	tg    *telegram.Fake
	tgC   *telegram.Client
	bot   *Bot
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
	rdb := redis.Connect(env.RedisAddr, 50)
	t.Cleanup(func() { _ = rdb.Close() })
	if err := rdb.FlushAll(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	f := &fixture{store: store, rdb: rdb, tg: &telegram.Fake{}}
	ts := httptest.NewServer(f.tg)
	t.Cleanup(ts.Close)
	f.tgC = &telegram.Client{BaseURL: ts.URL, Token: "test-token", HTTP: &http.Client{Timeout: 10 * time.Second}}
	f.bot = &Bot{TG: f.tgC, Store: store, RDB: rdb}
	return f
}

func (f *fixture) startPolling(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.bot.Poll(ctx, time.Second) }()
	t.Cleanup(func() { cancel(); <-done })
}

// user는 한 채팅의 사용자다. 입력 하나마다 봇 답장 하나를 기다린다.
type user struct {
	t      *testing.T
	f      *fixture
	chat   int64
	seen   int
	lastID int64 // 마지막 답장의 message_id(가짜 서버 순번)
}

func (u *user) wait() telegram.Sent {
	u.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		n := 0
		for i, m := range u.f.tg.Messages() {
			if m.ChatID != u.chat {
				continue
			}
			if n++; n > u.seen {
				u.seen, u.lastID = n, int64(i+1)
				return m
			}
		}
		if time.Now().After(deadline) {
			u.t.Fatalf("chat %d: no reply (seen %d)", u.chat, u.seen)
		}
	}
}

func (u *user) say(text string) telegram.Sent {
	u.t.Helper()
	var m telegram.Message
	m.Chat.ID, m.Text = u.chat, text
	u.f.tg.Push(telegram.Update{Message: &m})
	return u.wait()
}

func (u *user) press(data string) telegram.Sent {
	u.t.Helper()
	return u.pressOn(0, data)
}

// pressOn은 messageID 메시지에 달린 버튼을 누른다(0이면 메시지 정보 없음).
func (u *user) pressOn(messageID int64, data string) telegram.Sent {
	u.t.Helper()
	cq := telegram.CallbackQuery{ID: "cb", Data: data}
	cq.From.ID = u.chat
	if messageID != 0 {
		cq.Message = &telegram.Message{MessageID: messageID}
	}
	u.f.tg.Push(telegram.Update{CallbackQuery: &cq})
	return u.wait()
}

func expect(t *testing.T, m telegram.Sent, substr string) {
	t.Helper()
	if !strings.Contains(m.Text, substr) {
		t.Fatalf("reply %q does not contain %q", m.Text, substr)
	}
}

func hasButton(m telegram.Sent, data string) bool {
	for _, row := range m.Buttons {
		for _, b := range row {
			if b.Data == data {
				return true
			}
		}
	}
	return false
}

// S1 → S2 → S3: /start, /new 대화로 예약, 엔진이 그 예약으로 알림, /list·/off·/on·/pause·/delete.
func TestConversationToAlert(t *testing.T) {
	f := setup(t)
	f.startPolling(t)
	ctx := context.Background()
	u := &user{t: t, f: f, chat: 424242}

	expect(t, u.say("/start"), "/new")
	if n, _ := f.store.CountReservations(ctx, u.chat); n != 0 {
		t.Fatal("no reservation yet")
	}
	expect(t, u.say("/new"), "정류소 이름")
	expect(t, u.say("없는정류소"), "찾지 못했어요")
	m := u.say("강남")
	if !hasButton(m, "stop:ST100") || !hasButton(m, "stop:ST101") {
		t.Fatalf("stop candidates = %+v", m.Buttons)
	}
	m = u.press("stop:ST100")
	if !hasButton(m, "route:146") || !hasButton(m, "route:360") || hasButton(m, "route:740") {
		t.Fatalf("route buttons = %+v", m.Buttons)
	}
	m = u.press("route:146")
	if !hasButton(m, "days:weekdays") || !hasButton(m, "days:custom") {
		t.Fatalf("days buttons = %+v", m.Buttons)
	}
	expect(t, u.press("days:custom"), "요일")
	expect(t, u.say("월요일"), "일월화수목금토")
	// 오늘 감시에 걸리지 않게 내일 요일 하나만 고른다.
	tomorrow := string([]rune("일월화수목금토")[time.Now().In(domain.Seoul).AddDate(0, 0, 1).Weekday()])
	expect(t, u.say(tomorrow), "시작 시각")
	expect(t, u.say("7시"), "HH:MM")
	expect(t, u.say("23:30"), "끝 시각")
	expect(t, u.say("00:30"), "자정을 넘는")    // 자정 넘김 거절, 같은 단계에 머문다
	expect(t, u.press("stops:3"), "지난 버튼") // 아직 버튼 단계가 아니다
	m = u.say("24:00")
	if !hasButton(m, "stops:3") || !hasButton(m, "stops:5") {
		t.Fatalf("stops buttons = %+v", m.Buttons)
	}
	m = u.press("stops:3")
	expect(t, m, "강남역 146번 · "+tomorrow+" 23:30~24:00 · 3정거장 전")
	expect(t, u.press("confirm:yes"), "등록했어요")
	expect(t, u.press("confirm:yes"), "지난 버튼") // 두 번 눌러도 한 번만 등록

	// 바로 감시되도록 하루 종일 예약을 하나 더 만든다(버튼 경로: 평일/매일).
	u.say("/new")
	u.say("강남역")
	u.press("stop:ST100")
	u.press("route:146")
	expect(t, u.press("days:all"), "시작 시각")
	u.say("00:00")
	u.say("24:00")
	u.press("stops:3")
	expect(t, u.press("confirm:yes"), "매일 00:00~24:00")

	rs, err := f.store.ReservationsByChat(ctx, u.chat)
	if err != nil || len(rs) != 2 {
		t.Fatalf("reservations = %v %v", rs, err)
	}

	// 이미 감시 중이던 예약으로 둔다(첫 판정에 조건 안 차량은 알리지 않는 규칙은 엔진 테스트 TestNextBusOnly).
	for _, r := range rs {
		f.rdb.Set(ctx, fmt.Sprintf("seen:%d:%s", r.ID, domain.ServiceDate(time.Now())), "1", time.Hour)
	}
	// 엔진이 봇으로 만든 예약을 보고 알림을 보낸다(가짜 버스 API).
	fake := busapi.NewFake(map[string][]domain.Arrival{"ST100": {{RouteNo: "146", VehicleID: "V1", RemainingStops: 2}}})
	bs := httptest.NewServer(fake)
	defer bs.Close()
	cfg := engine.DefaultConfig()
	cfg.Tick = 200 * time.Millisecond
	cfg.PollWorkers, cfg.SendWorkers = 2, 2
	e := engine.New(cfg, f.rdb, f.store, &busapi.Client{BaseURL: bs.URL, HTTP: bs.Client()}, f.tgC)
	ectx, stopEngine := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- e.Run(ectx) }()
	alert := u.wait()
	stopEngine()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	expect(t, alert, "🚌 146번이 강남역 2정거장 전이에요.")

	m = u.say("/list")
	expect(t, m, "1. 강남역 146번 · "+tomorrow+" 23:30~24:00 · 3정거장 전 (켜짐)")
	expect(t, m, "2. 강남역 146번 · 매일 00:00~24:00")
	expect(t, u.say("/off 9"), "번호를 확인")
	expect(t, u.say("/off 2"), "2번 예약을 껐어요")
	expect(t, u.say("/list"), "00:00~24:00 · 3정거장 전 (꺼짐)")
	expect(t, u.say("/on 2"), "다시 켰어요")
	expect(t, u.say("/pause"), "오늘은 알림을 쉬어요")
	if all, _ := f.store.ActiveReservations(ctx, domain.ServiceDate(time.Now())); len(all) != 0 {
		t.Fatalf("paused user still scheduled: %v", all)
	}
	expect(t, u.say("/delete 1"), "삭제했어요")
	m = u.say("/list")
	if strings.Contains(m.Text, "23:30") || !strings.Contains(m.Text, "1. 강남역 146번 · 매일 00:00~24:00") {
		t.Fatalf("after delete: %q", m.Text)
	}
	expect(t, u.say("/hello"), "모르는 명령")
	expect(t, u.say("그냥 말"), "/new")
}

// 1인당 예약 5개까지. /new 시작과 등록 순간 모두 막는다.
func TestReservationLimit(t *testing.T) {
	f := setup(t)
	f.startPolling(t)
	ctx := context.Background()
	u := &user{t: t, f: f, chat: 555}
	r := domain.Reservation{ChatID: u.chat, StopID: "ST100", RouteNo: "146", Weekdays: domain.Weekdays, Start: 420, End: 480, StopsBefore: 3}
	for range 4 {
		if _, err := f.store.CreateReservation(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	// 4개일 때 /new를 시작해 두고, 확인 직전에 다른 경로로 5번째가 생긴다.
	u.say("/new")
	u.say("시청")
	u.press("stop:ST200")
	u.press("route:402")
	u.press("days:weekdays")
	u.say("07:00")
	u.say("08:00")
	u.press("stops:5")
	if _, err := f.store.CreateReservation(ctx, r); err != nil {
		t.Fatal(err)
	}
	expect(t, u.press("confirm:yes"), "5개까지")
	expect(t, u.say("/new"), "5개까지")
	if _, err := f.store.CreateReservation(ctx, r); err != postgres.ErrLimit {
		t.Fatalf("6th reservation err = %v, want ErrLimit", err)
	}
}

func TestWebhook(t *testing.T) {
	f := setup(t)
	h := f.bot.Webhook("hook-secret")
	body, _ := json.Marshal(map[string]any{"update_id": 1, "message": map[string]any{"chat": map[string]any{"id": 777}, "text": "/start"}})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/telegram/webhook", bytes.NewReader(body)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no secret = %d, want 401", rec.Code)
	}
	req := httptest.NewRequest("POST", "/telegram/webhook", bytes.NewReader(body))
	req.Header.Set("X-Telegram-Bot-Api-Secret-Token", "hook-secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("webhook = %d", rec.Code)
	}
	if msgs := f.tg.Messages(); len(msgs) != 1 || msgs[0].ChatID != 777 || !strings.Contains(msgs[0].Text, "/new") {
		t.Fatalf("webhook reply = %+v", msgs)
	}
}

func TestRoutesPerRow(t *testing.T) {
	for _, tc := range []struct {
		routes []string
		want   int
	}{
		{[]string{"146", "360", "9711"}, 4},
		{[]string{"146", "강남06-1"}, 3},
		{[]string{"146", "9303하남"}, 2},
		{[]string{"1550-1(예약)오산"}, 1},
	} {
		if got := routesPerRow(tc.routes); got != tc.want {
			t.Errorf("routesPerRow(%v) = %d, want %d", tc.routes, got, tc.want)
		}
	}
}

// manyRoutes는 노선 n개다. 서울 실제 노선 이름 모양(간선·지선·광역·심야·마을·경기 지역 표기)을 섞는다.
func manyRoutes(n int) []string {
	mixed := []string{"N13", "강남06-1", "9303하남", "M4403화성", "2000-1남양주", "1007(예약)화성", "8442출근", "9", "02", "3412"}
	out := append([]string(nil), mixed...)
	for i := 0; len(out) < n; i++ {
		out = append(out, fmt.Sprint(100+i*7))
	}
	return out[:n]
}

func buttonData(m telegram.Sent) []string {
	var out []string
	for _, row := range m.Buttons {
		for _, b := range row {
			out = append(out, b.Data)
		}
	}
	return out
}

func TestNaturalSort(t *testing.T) {
	routes := []string{"강남06-1", "N13", "9303하남", "1100", "146", "02", "9", "2000-2남양주", "2000-1남양주", "M4403화성", "360"}
	slices.SortFunc(routes, naturalCmp)
	want := []string{"02", "9", "146", "360", "1100", "2000-1남양주", "2000-2남양주", "9303하남", "M4403화성", "N13", "강남06-1"}
	if !slices.Equal(routes, want) {
		t.Fatalf("sorted = %v\nwant     %v", routes, want)
	}
}

// 노선 5개·13개·70개의 첫 화면, 쪽 이동, 콜백 데이터 길이(텔레그램 64바이트).
func TestRoutePage(t *testing.T) {
	for _, tc := range []struct {
		n, pages int
	}{{5, 0}, {12, 0}, {13, 2}, {70, 7}} {
		routes := manyRoutes(tc.n)
		slices.SortFunc(routes, naturalCmp)
		seen := map[string]bool{}
		for p := range max(tc.pages, 1) {
			rows := routePage(routes, p)
			for _, row := range rows {
				for _, b := range row {
					if len(b.Data) > 64 {
						t.Errorf("n=%d callback %q is %d bytes", tc.n, b.Data, len(b.Data))
					}
					if strings.HasPrefix(b.Data, "route:") {
						seen[b.Data] = true
					}
				}
			}
			if tc.pages == 0 {
				continue
			}
			nav := rows[len(rows)-1]
			if got := nav[slices.IndexFunc(nav, func(b telegram.Button) bool { return b.Data == "rpage:here" })].Text; got != fmt.Sprintf("%d/%d", p+1, tc.pages) {
				t.Errorf("n=%d page %d indicator = %q", tc.n, p, got)
			}
			hasPrev := nav[0].Text == "◀ 이전"
			hasNext := nav[len(nav)-1].Text == "다음 ▶"
			if hasPrev != (p > 0) || hasNext != (p < tc.pages-1) {
				t.Errorf("n=%d page %d nav = %+v", tc.n, p, nav)
			}
		}
		if len(seen) != tc.n {
			t.Errorf("n=%d: %d routes reachable across pages", tc.n, len(seen))
		}
	}
	// 범위를 벗어난 쪽은 끝 쪽으로 맞춘다(지난 버튼·조작된 값).
	routes := manyRoutes(70)
	if !slices.Equal(buttonData(telegram.Sent{Buttons: routePage(routes, 99)}), buttonData(telegram.Sent{Buttons: routePage(routes, 6)})) {
		t.Error("page 99 should clamp to last page")
	}
	// 노선 이름이 아주 길어도 64바이트를 넘지 않는지(서울 최장급 이름 + 여유).
	if d := "route:" + "1550-1(예약)오산" + "(퇴근)"; len(d) > 64 {
		t.Errorf("long route callback %d bytes", len(d))
	}
}

func TestMatchRoutes(t *testing.T) {
	routes := []string{"146", "1460", "147", "9303하남", "1000고양", "1000구리", "N13", "강남06-1", "740"}
	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"146", []string{"146"}},               // 정확히 같은 번호가 앞부분 일치(1460)보다 우선
		{"146번", []string{"146"}},              // "번" 붙여도
		{"9303", []string{"9303하남"}},           // 지역 표기 없이
		{"1000", []string{"1000고양", "1000구리"}}, // 같은 번호 다른 지역 → 후보
		{"14", []string{"146", "1460", "147"}}, // 앞부분 일치
		{"n13", []string{"N13"}},               // 소문자
		{"강남06", []string{"강남06-1"}},           // 마을버스 앞부분
		{"999", nil},                           // 없음
		{" ", nil},
	} {
		if got := matchRoutes(routes, tc.q); !slices.Equal(got, tc.want) {
			t.Errorf("matchRoutes(%q) = %v, want %v", tc.q, got, tc.want)
		}
	}
}

// 70개 노선 정류소: 첫 화면 → 다음 쪽(같은 메시지 버튼 수정) → 번호 입력(정확·앞부분·없음) → 예약 계속.
func TestManyRoutesConversation(t *testing.T) {
	f := setup(t)
	f.startPolling(t)
	ctx := context.Background()
	routes := manyRoutes(70)
	if _, err := f.store.Pool.Exec(ctx, `INSERT INTO stops (id, name) VALUES ('ST900', '양재역') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	for _, r := range routes {
		if _, err := f.store.Pool.Exec(ctx, `INSERT INTO routes (route_no, name) VALUES ($1, $1) ON CONFLICT DO NOTHING`, r); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Pool.Exec(ctx, `INSERT INTO stop_routes (stop_id, route_no) VALUES ('ST900', $1) ON CONFLICT DO NOTHING`, r); err != nil {
			t.Fatal(err)
		}
	}
	show := func(label string, m telegram.Sent) {
		t.Logf("[%s] text=%q editOf=%d", label, m.Text, m.EditOf)
		for _, row := range m.Buttons {
			var cells []string
			for _, b := range row {
				cells = append(cells, b.Text)
			}
			t.Logf("    | %s |", strings.Join(cells, " | "))
		}
	}
	u := &user{t: t, f: f, chat: 7070}
	u.say("/new")
	u.say("양재역")
	first := u.press("stop:ST900")
	firstID := u.lastID
	show("첫 화면", first)
	expect(t, first, "노선이 70개라 10개씩")
	expect(t, first, "버스 번호를 바로 입력해도 돼요")
	if d := buttonData(first); len(d) != 12 || d[0] != "route:02" || d[1] != "route:9" || !slices.Contains(d, "rpage:1") || slices.Contains(d, "rpage:-1") {
		t.Fatalf("first page = %v", d)
	}

	next := u.pressOn(firstID, "rpage:1")
	show("다음 쪽", next)
	if next.EditOf != firstID || next.Text != "" {
		t.Fatalf("next page should edit message %d, got %+v", firstID, next)
	}
	if d := buttonData(next); !slices.Contains(d, "rpage:0") || !slices.Contains(d, "rpage:2") || slices.Contains(d, "route:02") {
		t.Fatalf("second page = %v", d)
	}

	m := u.say("999")
	show("번호 없음", m)
	expect(t, m, "번호가 없어요")
	m = u.say("10")
	show("앞부분 일치", m)
	expect(t, m, "어느 버스인가요?")
	if d := buttonData(m); !slices.Equal(d, []string{"route:100", "route:107", "route:1007(예약)화성"}) {
		t.Fatalf("prefix candidates = %v", d)
	}
	m = u.say("9303")
	show("정확히 일치", m)
	expect(t, m, "9303번 (하남)을 골랐어요")
	if !hasButton(m, "days:weekdays") {
		t.Fatalf("after pick = %+v", m.Buttons)
	}
	u.press("days:weekdays")
	u.say("07:00")
	u.say("08:00")
	expect(t, u.press("stops:3"), "양재역 9303번 (하남)")
	expect(t, u.press("confirm:yes"), "등록했어요")
}
