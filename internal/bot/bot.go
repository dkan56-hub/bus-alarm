// Package bot은 텔레그램 봇 대화다(SSOT 3번 시나리오 S1·S3).
//
//	/start 사용자 연결 · /new 대화형 예약 · /list · /off n · /on n · /delete n · /pause(오늘만 쉬기) · /cancel
//	/now 정류소번호 [버스] 지금 도착 보기(now.go)
//
// /new 진행 상태는 Redis에 10분 동안만 둔다(conv:{chat}). 업데이트는 Poll(long polling) 또는 Webhook으로 받는다.
package bot

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/postgres"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/telegram"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
	"github.com/dkan56-hub/bus-alarm/internal/engine"
)

const convTTL = 10 * time.Minute

type Bot struct {
	TG    *telegram.Client
	Store *postgres.Store
	RDB   *redis.Client
	Now   func() time.Time // 테스트에서 바꾼다. nil이면 time.Now

	// 「지금 보기」(/now)
	Engine             *engine.Engine // 엔진의 정류소 조회(캐시·하루 한도 카운터)만 쓴다. Run하지 않는다
	NowDailyLimit      int            // 한 사람이 하루에 쓰는 횟수
	NowMinQuotaPercent int            // 공공 API 남은 호출이 하루 한도의 이 비율(%)보다 적으면 /now만 멈춘다
}

// 대화 단계.
const (
	stepStop       = "stop"        // 정류소 이름·번호 입력
	stepPickStop   = "pick_stop"   // 정류소 버튼
	stepRoute      = "route"       // 버스 번호 버튼
	stepDays       = "days"        // 평일/매일/직접 버튼
	stepDaysCustom = "days_custom" // 요일 글자 입력
	stepStart      = "start"       // 시작 시각 입력
	stepEnd        = "end"         // 끝 시각 입력
	stepStops      = "stops"       // 3/5정거장 전 버튼
	stepConfirm    = "confirm"     // 등록/취소 버튼
)

type conv struct {
	Step        string         `json:"step"`
	StopID      string         `json:"stopId,omitempty"`
	StopName    string         `json:"stopName,omitempty"`
	RouteNo     string         `json:"routeNo,omitempty"`
	Weekdays    []time.Weekday `json:"weekdays,omitempty"`
	Start       domain.Clock   `json:"start,omitempty"`
	End         domain.Clock   `json:"end,omitempty"`
	StopsBefore int            `json:"stopsBefore,omitempty"`
	Now         bool           `json:"now,omitempty"` // 예약이 아니라 「지금 보기」의 버스 고르기(stepRoute만 쓴다)
}

const help = `버스가 가까워지면 알려 드려요.
/new 새 예약 (정류소 → 버스 → 요일 → 시간대 → 알림 기준)
/now 정류소번호 버스 — 지금 어디쯤 오는지 보기. 예: /now 22173 146
/list 내 예약 · /off 번호 끄기 · /on 번호 켜기 · /delete 번호 삭제
/pause 오늘만 쉬기 · /cancel 진행 중인 등록 취소`

func (b *Bot) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

// Handle은 업데이트 하나를 처리한다. 사용자에게 보여 줄 실패는 답장으로 보내고, 내부 오류만 돌려준다.
func (b *Bot) Handle(ctx context.Context, u telegram.Update) error {
	switch {
	case u.CallbackQuery != nil:
		cq := u.CallbackQuery
		if err := b.TG.AnswerCallback(ctx, cq.ID); err != nil {
			slog.Warn("bot: answer callback", "err", err)
		}
		var msgID int64
		if cq.Message != nil {
			msgID = cq.Message.MessageID
		}
		return b.onButton(ctx, cq.From.ID, msgID, cq.Data) // 1:1 대화에서는 사용자 ID = chat_id
	case u.Message != nil && u.Message.Text != "":
		return b.onText(ctx, u.Message.Chat.ID, strings.TrimSpace(u.Message.Text))
	}
	return nil
}

func (b *Bot) say(ctx context.Context, chat int64, text string, rows ...[]telegram.Button) error {
	return b.TG.SendButtons(ctx, chat, text, rows)
}

func (b *Bot) onText(ctx context.Context, chat int64, text string) error {
	if strings.HasPrefix(text, "/") {
		cmd, arg, _ := strings.Cut(text, " ")
		cmd, _, _ = strings.Cut(cmd, "@") // 그룹에서 오는 /new@봇이름
		return b.onCommand(ctx, chat, cmd, strings.TrimSpace(arg))
	}
	c, err := b.load(ctx, chat)
	if err != nil {
		return err
	}
	if c == nil {
		return b.say(ctx, chat, "새 예약은 /new 로 시작해요. 도움말은 /start")
	}
	switch c.Step {
	case stepStop, stepPickStop:
		return b.askStopCandidates(ctx, chat, c, text)
	case stepRoute:
		return b.pickRouteByText(ctx, chat, c, text)
	case stepDaysCustom:
		days, err := domain.ParseWeekdays(text)
		if err != nil {
			return b.say(ctx, chat, err.Error()+"\n예: 월수금")
		}
		c.Weekdays, c.Step = days, stepStart
		return b.saveAndSay(ctx, chat, c, "시작 시각을 보내 주세요. 예: 07:00")
	case stepStart:
		t, err := domain.ParseClock(text)
		if err != nil || t >= 24*60 {
			return b.say(ctx, chat, "시작 시각은 HH:MM 형식이에요. 예: 07:00")
		}
		c.Start, c.Step = t, stepEnd
		return b.saveAndSay(ctx, chat, c, "끝 시각을 보내 주세요. 예: 08:00 (자정을 넘을 수 없어요)")
	case stepEnd:
		t, err := domain.ParseClock(text)
		if err != nil {
			return b.say(ctx, chat, "끝 시각은 HH:MM 형식이에요. 예: 08:00")
		}
		if t <= c.Start {
			return b.say(ctx, chat, fmt.Sprintf("끝 시각은 시작(%s)보다 늦어야 해요. 자정을 넘는 시간대는 받지 않아요(두 예약으로 나눠 주세요). 끝 시각을 다시 보내 주세요.", c.Start))
		}
		c.End, c.Step = t, stepStops
		return b.saveAndSay(ctx, chat, c, "몇 정거장 전에 알려 드릴까요?",
			[]telegram.Button{{Text: "3정거장 전", Data: "stops:3"}, {Text: "5정거장 전", Data: "stops:5"}})
	default:
		return b.say(ctx, chat, "아래 버튼에서 골라 주세요. 그만두려면 /cancel")
	}
}

func (b *Bot) onCommand(ctx context.Context, chat int64, cmd, arg string) error {
	switch cmd {
	case "/start", "/help":
		if _, err := b.Store.EnsureUser(ctx, chat); err != nil {
			return err
		}
		return b.say(ctx, chat, "안녕하세요! "+help)
	case "/new":
		n, err := b.Store.CountReservations(ctx, chat)
		if err != nil {
			return err
		}
		if n >= domain.MaxReservationsPerUser {
			return b.say(ctx, chat, fmt.Sprintf("예약은 %d개까지예요. /list 에서 /delete 번호 로 정리한 뒤 다시 해 주세요.", domain.MaxReservationsPerUser))
		}
		return b.saveAndSay(ctx, chat, &conv{Step: stepStop}, "타는 정류소 이름이나 번호(정류장 표지판의 5자리 숫자)를 보내 주세요. 예: 강남역 또는 22173")
	case "/cancel":
		if err := b.RDB.Del(ctx, convKey(chat)).Err(); err != nil {
			return err
		}
		return b.say(ctx, chat, "진행 중인 등록을 취소했어요.")
	case "/now":
		return b.nowCommand(ctx, chat, arg)
	case "/list":
		return b.list(ctx, chat)
	case "/off", "/on", "/delete":
		return b.change(ctx, chat, cmd, arg)
	case "/pause":
		if _, err := b.Store.EnsureUser(ctx, chat); err != nil {
			return err
		}
		if err := b.Store.PauseOn(ctx, chat, domain.ServiceDate(b.now())); err != nil {
			return err
		}
		return b.say(ctx, chat, "오늘은 알림을 쉬어요. 내일부터 다시 알려 드릴게요.")
	}
	return b.say(ctx, chat, "모르는 명령이에요.\n"+help)
}

func (b *Bot) askStopCandidates(ctx context.Context, chat int64, c *conv, q string) error {
	no, isNo := parseStopNo(q)
	stop, err := b.Store.Stop(ctx, no) // 번호가 맞으면 이름 후보를 거치지 않는다
	switch {
	case err == nil:
		return b.askRoute(ctx, chat, c, stop, stopLabel(stop))
	case !errors.Is(err, postgres.ErrNotFound):
		return err
	case isNo:
		return b.say(ctx, chat, fmt.Sprintf("%s번 정류소를 찾지 못했어요. 표지판의 5자리 번호를 다시 확인하거나 정류소 이름을 보내 주세요.", no))
	}
	stops, err := b.Store.SearchStops(ctx, q, 8)
	if err != nil {
		return err
	}
	if len(stops) == 0 {
		return b.say(ctx, chat, fmt.Sprintf("%q 정류소를 찾지 못했어요. 다른 이름으로 보내 주세요.", q))
	}
	rows := make([][]telegram.Button, len(stops))
	for i, s := range stops {
		rows[i] = []telegram.Button{{Text: stopLabel(s), Data: "stop:" + s.ID}}
	}
	c.Step = stepPickStop
	return b.saveAndSay(ctx, chat, c, "정류소를 골라 주세요. 없으면 다른 이름을 보내 주세요.", rows...)
}

// askRoute는 고른 정류소의 노선 버튼을 보여 준다. label은 정류소를 부르는 말이다.
func (b *Bot) askRoute(ctx context.Context, chat int64, c *conv, stop postgres.Stop, label string) error {
	routes, err := b.routesAt(ctx, stop.ID)
	if err != nil {
		return err
	}
	if len(routes) == 0 {
		text := "이 정류소를 지나는 버스 정보가 없어요."
		if !c.Now {
			text += " 다른 정류소를 보내 주세요."
		}
		return b.say(ctx, chat, text)
	}
	c.StopID, c.StopName, c.Step = stop.ID, stop.Name, stepRoute
	text := label + c.routeQuestion()
	if len(routes) > maxRouteButtons {
		text += fmt.Sprintf(" 노선이 %d개라 %d개씩 보여 드려요.\n버스 번호를 바로 입력해도 돼요. 예: %s",
			len(routes), routesPerPage, routeNumber(routes[0]))
	}
	return b.saveAndSay(ctx, chat, c, text, routePage(routes, 0)...)
}

func (c *conv) routeQuestion() string {
	if c.Now {
		return "에서 지금 볼 버스를 골라 주세요."
	}
	return "에서 탈 버스를 골라 주세요."
}

// routesPerRow는 버튼 글자가 잘리지 않게 한 줄 개수를 고른다(휴대폰 화면 기준, 버튼 하나에 한글 약 12자).
// "146번"뿐이면 4개, "9303번 (하남)"처럼 구분이 붙으면 2개, 아주 길면 1개.
func routesPerRow(routes []string) int {
	longest := 0
	for _, r := range routes {
		longest = max(longest, utf8.RuneCountInString(domain.RouteLabel(r)))
	}
	switch {
	case longest <= 6:
		return 4
	case longest <= 8:
		return 3
	case longest <= 14:
		return 2
	default:
		return 1
	}
}

// 노선이 maxRouteButtons개를 넘으면 routesPerPage개씩 나눠 보이고 번호 입력을 함께 받는다.
// 콜백 데이터는 "route:"+노선 이름(서울 노선 이름은 길어야 20바이트 남짓) 또는 "rpage:"+쪽 번호로 64바이트 제한 안이다.
const (
	maxRouteButtons = 12
	routesPerPage   = 10
)

// routesAt은 정류소를 지나는 노선을 번호 자연 정렬(146 < 360 < 1100 < N13 < 강남06)로 돌려준다.
func (b *Bot) routesAt(ctx context.Context, stopID string) ([]string, error) {
	routes, err := b.Store.RoutesAt(ctx, stopID)
	slices.SortFunc(routes, naturalCmp)
	return routes, err
}

// naturalCmp는 숫자 부분을 수로 비교한다("9" < "10", "2000-1" < "2000-2").
func naturalCmp(a, b string) int {
	for a != "" && b != "" {
		na, ra := leadingDigits(a)
		nb, rb := leadingDigits(b)
		switch {
		case na != "" && nb != "":
			if c := cmp.Compare(len(strings.TrimLeft(na, "0")), len(strings.TrimLeft(nb, "0"))); c != 0 {
				return c
			}
			if c := strings.Compare(strings.TrimLeft(na, "0"), strings.TrimLeft(nb, "0")); c != 0 {
				return c
			}
			a, b = ra, rb
		case na != "" || nb != "": // 숫자가 글자보다 앞
			return cmp.Compare(nb, na)
		default:
			x, sa := utf8.DecodeRuneInString(a)
			y, sb := utf8.DecodeRuneInString(b)
			if x != y {
				return cmp.Compare(x, y)
			}
			a, b = a[sa:], b[sb:]
		}
	}
	return cmp.Compare(len(a), len(b))
}

func leadingDigits(s string) (digits, rest string) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i], s[i:]
}

// routeButtons는 노선 버튼을 한 줄 개수에 맞춰 줄로 나눈다.
func routeButtons(routes []string) [][]telegram.Button {
	var rows [][]telegram.Button
	for chunk := range slices.Chunk(routes, routesPerRow(routes)) {
		row := make([]telegram.Button, len(chunk))
		for i, r := range chunk {
			row[i] = telegram.Button{Text: domain.RouteLabel(r), Data: "route:" + r}
		}
		rows = append(rows, row)
	}
	return rows
}

// routePage는 노선 버튼 한 화면이다. maxRouteButtons개 이하면 모두, 넘으면 page쪽 routesPerPage개와 이전·다음 버튼.
func routePage(routes []string, page int) [][]telegram.Button {
	if len(routes) <= maxRouteButtons {
		return routeButtons(routes)
	}
	last := (len(routes) - 1) / routesPerPage
	page = min(max(page, 0), last)
	rows := routeButtons(routes[page*routesPerPage : min((page+1)*routesPerPage, len(routes))])
	var nav []telegram.Button
	if page > 0 {
		nav = append(nav, telegram.Button{Text: "◀ 이전", Data: "rpage:" + strconv.Itoa(page-1)})
	}
	nav = append(nav, telegram.Button{Text: fmt.Sprintf("%d/%d", page+1, last+1), Data: "rpage:here"})
	if page < last {
		nav = append(nav, telegram.Button{Text: "다음 ▶", Data: "rpage:" + strconv.Itoa(page+1)})
	}
	return append(rows, nav)
}

// routeNumber는 노선 이름의 번호 부분이다: "9303하남" → "9303", "강남06-1" → "강남06-1".
func routeNumber(route string) string {
	return strings.TrimSuffix(strings.Fields(domain.RouteLabel(route))[0], "번")
}

// matchRoutes는 입력한 버스 번호와 맞는 노선이다. 번호가 정확히 같은 노선이 있으면 그것만, 없으면 번호가 입력으로 시작하는 노선.
func matchRoutes(routes []string, q string) []string {
	q = strings.ToUpper(strings.ReplaceAll(strings.TrimSuffix(strings.TrimSpace(q), "번"), " ", ""))
	if q == "" {
		return nil
	}
	var exact, prefix []string
	for _, r := range routes {
		n := strings.ToUpper(routeNumber(r))
		switch {
		case r == q || n == q:
			exact = append(exact, r)
		case strings.HasPrefix(n, q):
			prefix = append(prefix, r)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return prefix
}

// pickRouteByText는 버스 번호 입력이다. 하나만 맞으면 고르고, 여럿이면 후보 버튼, 없으면 다시 묻는다.
func (b *Bot) pickRouteByText(ctx context.Context, chat int64, c *conv, q string) error {
	routes, err := b.routesAt(ctx, c.StopID)
	if err != nil {
		return err
	}
	found := matchRoutes(routes, q)
	switch {
	case len(found) == 1:
		return b.chooseRoute(ctx, chat, c, found[0])
	case len(found) == 0:
		var rows [][]telegram.Button
		if c.Now { // /now 정류소 버스 로 바로 오면 아직 노선 버튼을 보여 준 적이 없다
			rows = routePage(routes, 0)
		}
		return b.saveAndSay(ctx, chat, c, fmt.Sprintf("이 정류소를 지나는 버스 중 %q 번호가 없어요. 버스 번호를 다시 보내거나 버튼에서 골라 주세요.", q), rows...)
	}
	text := "어느 버스인가요?"
	if len(found) > routesPerPage {
		found, text = found[:routesPerPage], fmt.Sprintf("맞는 버스가 많아요. 앞 %d개만 보여 드려요. 번호를 더 입력해도 돼요.", routesPerPage)
	}
	return b.saveAndSay(ctx, chat, c, text, routeButtons(found)...)
}

func (b *Bot) chooseRoute(ctx context.Context, chat int64, c *conv, route string) error {
	if c.Now { // 진행 상태는 그대로 둔다. 같은 버튼을 다시 누르면 새로 볼 수 있다
		return b.answerNow(ctx, chat, c.StopID, c.StopName, route)
	}
	c.RouteNo, c.Step = route, stepDays
	return b.saveAndSay(ctx, chat, c, domain.RouteLabel(route)+"을 골랐어요. 어느 요일에 알려 드릴까요?",
		[]telegram.Button{{Text: "평일", Data: "days:weekdays"}, {Text: "매일", Data: "days:all"}, {Text: "직접 고르기", Data: "days:custom"}})
}

// stopLabel은 같은 이름의 정류소(길 양쪽 등)를 구분하도록 다음 정류소와 번호를 붙인다.
func stopLabel(s postgres.Stop) string {
	if s.Next == "" {
		return fmt.Sprintf("%s (%s)", s.Name, s.ID)
	}
	return fmt.Sprintf("%s → %s 방면 (%s)", s.Name, s.Next, s.ID)
}

func (b *Bot) onButton(ctx context.Context, chat, msgID int64, data string) error {
	kind, val, _ := strings.Cut(data, ":")
	if kind == "now" { // /list의 「지금 보기」. 대화 단계와 상관없이 언제나 쓸 수 있다
		return b.nowButton(ctx, chat, val)
	}
	c, err := b.load(ctx, chat)
	if err != nil {
		return err
	}
	want := map[string]string{"stop": stepPickStop, "route": stepRoute, "rpage": stepRoute, "days": stepDays, "stops": stepStops, "confirm": stepConfirm}[kind]
	if c == nil || c.Step != want {
		return b.say(ctx, chat, "지난 버튼이에요. 새 예약은 /new 로 시작해요.")
	}
	switch kind {
	case "stop":
		stop, err := b.Store.Stop(ctx, val)
		if errors.Is(err, postgres.ErrNotFound) {
			return b.say(ctx, chat, "없는 정류소예요. 이름을 다시 보내 주세요.")
		}
		if err != nil {
			return err
		}
		return b.askRoute(ctx, chat, c, stop, stop.Name)
	case "rpage":
		if val == "here" { // 쪽 표시 버튼. 같은 버튼으로 고치면 텔레그램이 400(message is not modified)
			return nil
		}
		routes, err := b.routesAt(ctx, c.StopID)
		if err != nil {
			return err
		}
		page, _ := strconv.Atoi(val)
		rows := routePage(routes, page)
		if msgID == 0 { // 버튼이 달린 메시지를 모르면 새로 보낸다
			return b.say(ctx, chat, c.StopName+c.routeQuestion(), rows...)
		}
		return b.TG.EditButtons(ctx, chat, msgID, rows)
	case "route":
		routes, err := b.Store.RoutesAt(ctx, c.StopID)
		if err != nil {
			return err
		}
		if !slices.Contains(routes, val) {
			return b.say(ctx, chat, "이 정류소를 지나지 않는 버스예요. 버튼에서 골라 주세요.")
		}
		return b.chooseRoute(ctx, chat, c, val)
	case "days":
		switch val {
		case "weekdays":
			c.Weekdays = domain.Weekdays
		case "all":
			c.Weekdays = domain.Everyday
		default:
			c.Step = stepDaysCustom
			return b.saveAndSay(ctx, chat, c, "요일을 보내 주세요. 예: 월수금")
		}
		c.Step = stepStart
		return b.saveAndSay(ctx, chat, c, "시작 시각을 보내 주세요. 예: 07:00")
	case "stops":
		n, _ := strconv.Atoi(val)
		if n != 3 && n != 5 {
			return b.say(ctx, chat, "버튼에서 골라 주세요.")
		}
		c.StopsBefore, c.Step = n, stepConfirm
		return b.saveAndSay(ctx, chat, c, "이대로 등록할까요?\n"+summary(c.reservation(chat)),
			[]telegram.Button{{Text: "등록", Data: "confirm:yes"}, {Text: "취소", Data: "confirm:no"}})
	case "confirm":
		if err := b.RDB.Del(ctx, convKey(chat)).Err(); err != nil {
			return err
		}
		if val != "yes" {
			return b.say(ctx, chat, "등록을 취소했어요.")
		}
		r := c.reservation(chat)
		if err := r.Validate(); err != nil {
			return b.say(ctx, chat, "등록할 수 없어요: "+err.Error())
		}
		created, err := b.Store.CreateReservation(ctx, r)
		switch {
		case errors.Is(err, postgres.ErrLimit):
			return b.say(ctx, chat, fmt.Sprintf("예약은 %d개까지예요. /list 에서 정리해 주세요.", domain.MaxReservationsPerUser))
		case errors.Is(err, postgres.ErrUnknownStopRoute):
			return b.say(ctx, chat, "정류소와 버스 정보가 바뀌었어요. /new 로 다시 해 주세요.")
		case err != nil:
			return err
		}
		return b.say(ctx, chat, fmt.Sprintf("등록했어요. %s %s~%s에 지켜볼게요.\n%s",
			domain.WeekdaysLabel(created.Weekdays), created.Start, created.End, summary(created)))
	}
	return nil
}

func (c *conv) reservation(chat int64) domain.Reservation {
	return domain.Reservation{
		ChatID: chat, StopID: c.StopID, StopName: c.StopName, RouteNo: c.RouteNo, Weekdays: c.Weekdays,
		Start: c.Start, End: c.End, StopsBefore: c.StopsBefore,
	}
}

func summary(r domain.Reservation) string {
	return fmt.Sprintf("%s %s · %s %s~%s · %d정거장 전", r.StopName, domain.RouteLabel(r.RouteNo), domain.WeekdaysLabel(r.Weekdays), r.Start, r.End, r.StopsBefore)
}

func (b *Bot) list(ctx context.Context, chat int64) error {
	rs, err := b.Store.ReservationsByChat(ctx, chat)
	if err != nil {
		return err
	}
	if len(rs) == 0 {
		return b.say(ctx, chat, "예약이 없어요. /new 로 만들어 보세요.")
	}
	var sb strings.Builder
	sb.WriteString("내 예약\n")
	var rows [][]telegram.Button
	for i, r := range rs {
		state := "켜짐"
		if !r.Active {
			state = "꺼짐"
		}
		fmt.Fprintf(&sb, "%d. %s (%s)\n", i+1, summary(r), state)
		rows = append(rows, []telegram.Button{{Text: fmt.Sprintf("%d. %s 지금 보기", i+1, domain.RouteLabel(r.RouteNo)), Data: "now:" + r.StopID + ":" + r.RouteNo}})
	}
	sb.WriteString("/off 번호 · /on 번호 · /delete 번호")
	return b.say(ctx, chat, sb.String(), rows...)
}

// change는 /off·/on·/delete n 이다. n은 /list의 번호이고, 자기 예약만 바꿀 수 있다.
func (b *Bot) change(ctx context.Context, chat int64, cmd, arg string) error {
	rs, err := b.Store.ReservationsByChat(ctx, chat)
	if err != nil {
		return err
	}
	n, err := strconv.Atoi(arg)
	if err != nil || n < 1 || n > len(rs) {
		return b.say(ctx, chat, fmt.Sprintf("번호를 확인해 주세요. 예: %s 1 (/list 에서 번호 확인)", cmd))
	}
	r := rs[n-1]
	var msg string
	switch cmd {
	case "/off":
		err, msg = b.Store.SetActive(ctx, r.ID, false), "껐어요"
	case "/on":
		err, msg = b.Store.SetActive(ctx, r.ID, true), "다시 켰어요"
	default:
		err, msg = b.Store.Delete(ctx, r.ID), "삭제했어요"
	}
	if err != nil {
		return err
	}
	return b.say(ctx, chat, fmt.Sprintf("%d번 예약을 %s: %s", n, msg, summary(r)))
}

func convKey(chat int64) string { return "conv:" + strconv.FormatInt(chat, 10) }

func (b *Bot) load(ctx context.Context, chat int64) (*conv, error) {
	raw, err := b.RDB.Get(ctx, convKey(chat)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c conv
	if json.Unmarshal(raw, &c) != nil {
		return nil, nil // 형식이 바뀐 옛 상태는 없는 것으로 본다
	}
	return &c, nil
}

func (b *Bot) saveAndSay(ctx context.Context, chat int64, c *conv, text string, rows ...[]telegram.Button) error {
	raw, _ := json.Marshal(c)
	if err := b.RDB.Set(ctx, convKey(chat), raw, convTTL).Err(); err != nil {
		return err
	}
	return b.say(ctx, chat, text, rows...)
}

// Poll은 long polling(getUpdates)으로 업데이트를 받는다. 개발·로컬용이며 공개 URL이 필요 없다.
// 같은 봇 토큰으로 Poll은 한 프로세스만 돌려야 한다(텔레그램이 409로 거절).
func (b *Bot) Poll(ctx context.Context, wait time.Duration) {
	if err := b.TG.DeleteWebhook(ctx); err != nil {
		slog.Warn("bot: delete webhook", "err", err)
	}
	slog.Info("bot: long polling started")
	var offset int64
	for ctx.Err() == nil {
		ups, err := b.TG.GetUpdates(ctx, offset, wait)
		if err != nil {
			if ctx.Err() == nil {
				slog.Error("bot: getUpdates", "err", err)
				time.Sleep(2 * time.Second)
			}
			continue
		}
		for _, u := range ups {
			b.handleLogged(context.WithoutCancel(ctx), u)
			offset = u.UpdateID + 1
		}
	}
}

func (b *Bot) handleLogged(ctx context.Context, u telegram.Update) {
	if err := b.Handle(ctx, u); err != nil {
		slog.Error("bot: handle update", "update", u.UpdateID, "err", err)
	}
}

// Webhook은 운영용 웹훅 처리기다. 텔레그램이 보내는 비밀 헤더가 secret과 같아야 받는다.
// 처리 중 오류가 나도 200을 돌려준다(텔레그램이 같은 업데이트를 계속 다시 보내지 않게).
func (b *Bot) Webhook(secret string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Telegram-Bot-Api-Secret-Token")), []byte(secret)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var u telegram.Update
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&u); err != nil {
			http.Error(w, "bad update", http.StatusBadRequest)
			return
		}
		b.handleLogged(context.WithoutCancel(r.Context()), u)
	})
}
