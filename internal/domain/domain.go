// Package domain은 예약 규칙, 알림 조건, 멱등 키를 담는다. 외부 의존 없음.
package domain

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Seoul은 MVP의 유일한 시간대다. 예약의 timezone 컬럼도 이 값만 쓴다.
var Seoul = mustLoad("Asia/Seoul")

func mustLoad(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

// Reservation은 "요일·시간대 동안 이 정류소의 이 버스가 N정거장 이내면 알려 줘"라는 예약이다.
type Reservation struct {
	ID          int64          `json:"id"`
	ChatID      int64          `json:"chatId"`
	StopID      string         `json:"stopId"`
	StopName    string         `json:"stopName,omitempty"` // 읽기 전용(정류소 마스터)
	RouteNo     string         `json:"routeNo"`
	Weekdays    []time.Weekday `json:"weekdays"` // 0=일 … 6=토
	Start       Clock          `json:"start"`    // 포함
	End         Clock          `json:"end"`      // 제외
	StopsBefore int            `json:"stopsBefore"`
	Active      bool           `json:"active"`
}

// Clock은 하루 안의 시각(분 단위)이다. JSON은 "07:30".
type Clock int

func ParseClock(s string) (Clock, error) {
	if s == "24:00" { // 하루 끝까지 감시하는 끝 시각
		return 24 * 60, nil
	}
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, fmt.Errorf("시각 형식은 HH:MM: %q", s)
	}
	return Clock(t.Hour()*60 + t.Minute()), nil
}

func (c Clock) String() string { return fmt.Sprintf("%02d:%02d", int(c)/60, int(c)%60) }

func (c Clock) MarshalJSON() ([]byte, error) { return []byte(`"` + c.String() + `"`), nil }

func (c *Clock) UnmarshalJSON(b []byte) error {
	if len(b) < 2 || b[0] != '"' || b[len(b)-1] != '"' {
		return fmt.Errorf("시각은 문자열 \"HH:MM\": %s", b)
	}
	v, err := ParseClock(string(b[1 : len(b)-1]))
	*c = v
	return err
}

const (
	MaxStopsBefore         = 20
	MaxReservationsPerUser = 5 // 1인당 예약 수(삭제한 것 제외)
	MaxAlertsPerDay        = 3 // 예약 하나가 하루에 보내는 알림 수
)

// Validate는 저장 전에 예약 규칙을 확인한다. DB CHECK와 같은 규칙이다.
func (r Reservation) Validate() error {
	switch {
	case r.ChatID == 0:
		return errors.New("chatId가 필요합니다")
	case r.StopID == "" || r.RouteNo == "":
		return errors.New("stopId와 routeNo가 필요합니다")
	case len(r.Weekdays) == 0:
		return errors.New("요일을 하나 이상 고르세요")
	case r.Start < 0 || r.End > 24*60:
		return errors.New("시각 범위가 잘못되었습니다")
	case r.Start >= r.End:
		// MVP: 자정을 넘는 시간대(예: 23:30~00:30)는 받지 않는다. 두 예약으로 나눠 등록한다.
		return errors.New("끝 시각은 시작 시각보다 늦어야 합니다(자정 넘김 불가)")
	case r.StopsBefore < 1 || r.StopsBefore > MaxStopsBefore:
		return fmt.Errorf("몇 정거장 전은 1~%d", MaxStopsBefore)
	}
	for _, d := range r.Weekdays {
		if d < time.Sunday || d > time.Saturday {
			return fmt.Errorf("요일 값은 0~6: %d", d)
		}
	}
	return nil
}

// WatchingAt은 now(어느 시간대든)를 서울 시각으로 바꿔 이 예약의 감시 시간대 안인지 본다.
func (r Reservation) WatchingAt(now time.Time) bool {
	if !r.Active {
		return false
	}
	local := now.In(Seoul)
	m := Clock(local.Hour()*60 + local.Minute())
	if m < r.Start || m >= r.End {
		return false
	}
	for _, d := range r.Weekdays {
		if d == local.Weekday() {
			return true
		}
	}
	return false
}

// ServiceDate는 멱등 키와 발송 기록에 쓰는 서울 기준 날짜다.
func ServiceDate(now time.Time) string { return now.In(Seoul).Format(time.DateOnly) }

// Arrival은 공공 API 정류소 조회 결과의 버스 한 대다.
type Arrival struct {
	RouteNo        string `json:"routeNo"`
	VehicleID      string `json:"vehicleId"`
	RemainingStops int    `json:"remainingStops"`
	Minutes        int    `json:"minutes,omitempty"` // 도착까지 약 몇 분. 0이면 모름
}

// ShouldNotify는 이 버스가 예약 조건(같은 노선, N정거장 이내)에 맞는지 본다.
func (r Reservation) ShouldNotify(a Arrival) bool {
	return a.RouteNo == r.RouteNo && a.VehicleID != "" && a.RemainingStops >= 0 && a.RemainingStops <= r.StopsBefore
}

// SentKey는 같은 날 같은 차량으로 두 번 알리지 않기 위한 멱등 키다.
func SentKey(reservationID int64, date, vehicleID string) string {
	return fmt.Sprintf("sent:%d:%s:%s", reservationID, date, vehicleID)
}

// Message는 사용자에게 보낼 알림 문구다. minutes가 0이면 도착 예정 시간을 넣지 않는다.
// 1정거장 이하는 "곧 도착", 그 밖은 남은 정거장 수.
func Message(routeNo, stopName string, remainingStops, minutes int) string {
	eta := ""
	if minutes > 0 {
		eta = fmt.Sprintf("약 %d분", minutes)
	}
	route := RouteLabel(routeNo)
	switch {
	case remainingStops <= 1 && eta != "":
		return fmt.Sprintf("🚌 %s이 %s에 곧 도착해요(%s).", route, stopName, eta)
	case remainingStops <= 1:
		return fmt.Sprintf("🚌 %s이 %s에 곧 도착해요.", route, stopName)
	case eta != "":
		return fmt.Sprintf("🚌 %s이 %s %d정거장 전이에요(%s).", route, stopName, remainingStops, eta)
	default:
		return fmt.Sprintf("🚌 %s이 %s %d정거장 전이에요.", route, stopName, remainingStops)
	}
}

// NowMessage는 「지금 보기」 답이다: 그 노선의 가장 가까운 버스 두 대.
// "🚌 146번 · 강남역: 첫차 4정거장 전(약 7분), 다음 차 9정거장 전(약 18분)"
func NowMessage(routeNo, stopName string, arrivals []Arrival) string {
	var buses []Arrival
	for _, a := range arrivals {
		if a.RouteNo == routeNo {
			buses = append(buses, a)
		}
	}
	head := fmt.Sprintf("🚌 %s · %s: ", RouteLabel(routeNo), stopName)
	if len(buses) == 0 {
		return head + "지금 오고 있는 버스가 없어요."
	}
	slices.SortStableFunc(buses, func(a, b Arrival) int { return a.RemainingStops - b.RemainingStops })
	var parts []string
	for i, name := range []string{"첫차", "다음 차"} {
		if i >= len(buses) {
			break
		}
		where := fmt.Sprintf("%d정거장 전", buses[i].RemainingStops)
		if buses[i].RemainingStops <= 1 { // Message와 같은 기준
			where = "곧 도착"
		}
		if buses[i].Minutes > 0 {
			where += fmt.Sprintf("(약 %d분)", buses[i].Minutes)
		}
		parts = append(parts, name+" "+where)
	}
	return head + strings.Join(parts, ", ")
}

// 노선 이름 = 번호 + 구분. 서울 버스 API의 노선명(busRouteNm, rtNm)은 경기·인천 노선에 지역을 붙이고
// ("9303하남", "2000-1남양주", "1007(예약)화성", "M4403화성", "P9201(퇴근)용인"), 서울 노선 일부에 출근·퇴근 같은 구분을 붙인다("8442출근").
// 안내용 이름(busRouteAbrv)은 "9303"으로 지역이 없어 같은 번호의 다른 지역 노선을 구분하지 못한다(1000고양·1000구리).
// 마을버스("강남06-1")는 이름이 지역으로 시작하므로 그대로 둔다.
var routeNameRe = regexp.MustCompile(`^([A-Z]?\d+(?:-\d+)?[A-Z]?)(\D.*)$`)

// RouteLabel은 노선 이름을 사용자에게 보일 표기로 바꾼다: "146" → "146번", "9303하남" → "9303번 (하남)".
func RouteLabel(routeNo string) string {
	m := routeNameRe.FindStringSubmatch(routeNo)
	if m == nil {
		return routeNo + "번"
	}
	tag := strings.Join(strings.Fields(strings.NewReplacer("(", " ", ")", " ").Replace(m[2])), " ")
	return m[1] + "번 (" + tag + ")"
}

var (
	Weekdays = []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}
	Everyday = []time.Weekday{time.Sunday, time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday}
	dayNames = []rune("일월화수목금토")
)

// ParseWeekdays는 "월수금", "월,수,금", "토 일" 같은 입력을 요일 목록(일~토 순)으로 바꾼다.
func ParseWeekdays(s string) ([]time.Weekday, error) {
	var set [7]bool
	for _, r := range s {
		if strings.ContainsRune(" ,·/", r) {
			continue
		}
		i := slices.Index(dayNames, r)
		if i < 0 {
			return nil, fmt.Errorf("요일은 일월화수목금토 중에서 골라 주세요: %q", string(r))
		}
		set[i] = true
	}
	var out []time.Weekday
	for i, on := range set {
		if on {
			out = append(out, time.Weekday(i))
		}
	}
	if len(out) == 0 {
		return nil, errors.New("요일을 하나 이상 보내 주세요")
	}
	return out, nil
}

// WeekdaysLabel은 "평일", "매일", "월·수·금" 같은 표시용 문구다.
func WeekdaysLabel(days []time.Weekday) string {
	switch {
	case slices.Equal(days, Weekdays):
		return "평일"
	case slices.Equal(days, Everyday):
		return "매일"
	}
	names := make([]string, len(days))
	for i, d := range days {
		names[i] = string(dayNames[d])
	}
	return strings.Join(names, "·")
}
