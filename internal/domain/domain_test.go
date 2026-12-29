package domain

import (
	"encoding/json"
	"testing"
	"time"
)

func weekdayRes() Reservation {
	return Reservation{
		ID: 7, ChatID: 1, StopID: "ST100", RouteNo: "146",
		Weekdays: []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday},
		Start:    7 * 60, End: 8 * 60, StopsBefore: 3, Active: true,
	}
}

func TestValidate(t *testing.T) {
	ok := weekdayRes()
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid reservation rejected: %v", err)
	}
	cases := map[string]func(*Reservation){
		"midnight crossing": func(r *Reservation) { r.Start, r.End = 23*60+30, 30 },
		"empty window":      func(r *Reservation) { r.End = r.Start },
		"no weekdays":       func(r *Reservation) { r.Weekdays = nil },
		"bad weekday":       func(r *Reservation) { r.Weekdays = []time.Weekday{7} },
		"zero stops":        func(r *Reservation) { r.StopsBefore = 0 },
		"too many stops":    func(r *Reservation) { r.StopsBefore = MaxStopsBefore + 1 },
		"no chat":           func(r *Reservation) { r.ChatID = 0 },
		"no route":          func(r *Reservation) { r.RouteNo = "" },
	}
	for name, mut := range cases {
		r := weekdayRes()
		mut(&r)
		if r.Validate() == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestWatchingAt(t *testing.T) {
	r := weekdayRes()
	seoul := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, Seoul)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	// 2026-12-21은 월요일, 2026-12-26은 토요일.
	cases := []struct {
		at   time.Time
		want bool
	}{
		{seoul("2026-12-21 06:59"), false},
		{seoul("2026-12-21 07:00"), true}, // 시작 포함
		{seoul("2026-12-21 07:59"), true},
		{seoul("2026-12-21 08:00"), false}, // 끝 제외
		{seoul("2026-12-26 07:30"), false}, // 토요일
		// UTC 22:30 일요일 = 서울 07:30 월요일: 서버 시간대와 무관하게 서울 기준으로 판단
		{time.Date(2026, 12, 20, 22, 30, 0, 0, time.UTC), true},
		// UTC 22:30 금요일 = 서울 07:30 토요일
		{time.Date(2026, 12, 25, 22, 30, 0, 0, time.UTC), false},
	}
	for _, c := range cases {
		if got := r.WatchingAt(c.at); got != c.want {
			t.Errorf("WatchingAt(%v) = %v, want %v", c.at, got, c.want)
		}
	}
	r.Active = false
	if r.WatchingAt(seoul("2026-12-21 07:30")) {
		t.Error("inactive reservation must not be watched")
	}

	allDay := weekdayRes()
	allDay.Start, allDay.End = 0, 24*60
	if !allDay.WatchingAt(seoul("2026-12-21 23:59")) || !allDay.WatchingAt(seoul("2026-12-21 00:00")) {
		t.Error("00:00~24:00 must cover the whole day")
	}
}

func TestServiceDateUsesSeoul(t *testing.T) {
	// UTC 15:30 12/21 = 서울 00:30 12/22: 자정 직후 날짜가 바뀌어 멱등 키가 새로 생긴다.
	if got := ServiceDate(time.Date(2026, 12, 21, 15, 30, 0, 0, time.UTC)); got != "2026-12-22" {
		t.Fatalf("ServiceDate = %s", got)
	}
}

func TestShouldNotify(t *testing.T) {
	r := weekdayRes()
	cases := []struct {
		a    Arrival
		want bool
	}{
		{Arrival{RouteNo: "146", VehicleID: "V1", RemainingStops: 3}, true}, // 경계 포함
		{Arrival{RouteNo: "146", VehicleID: "V1", RemainingStops: 0}, true},
		{Arrival{RouteNo: "146", VehicleID: "V1", RemainingStops: 4}, false},
		{Arrival{RouteNo: "360", VehicleID: "V1", RemainingStops: 1}, false}, // 다른 노선
		{Arrival{RouteNo: "146", VehicleID: "", RemainingStops: 1}, false},   // 차량 ID 없으면 멱등 키를 못 만든다
		{Arrival{RouteNo: "146", VehicleID: "V1", RemainingStops: -1}, false},
	}
	for _, c := range cases {
		if got := r.ShouldNotify(c.a); got != c.want {
			t.Errorf("ShouldNotify(%+v) = %v, want %v", c.a, got, c.want)
		}
	}
}

func TestSentKey(t *testing.T) {
	if got := SentKey(7, "2026-12-22", "V1"); got != "sent:7:2026-12-22:V1" {
		t.Fatalf("SentKey = %s", got)
	}
	if SentKey(7, "2026-12-22", "V1") == SentKey(7, "2026-12-23", "V1") {
		t.Fatal("different dates must give different keys")
	}
}

func TestClockJSON(t *testing.T) {
	var v struct{ C Clock }
	if err := json.Unmarshal([]byte(`{"C":"07:05"}`), &v); err != nil || v.C != 7*60+5 {
		t.Fatalf("unmarshal: %v %v", v.C, err)
	}
	b, _ := json.Marshal(v)
	if string(b) != `{"C":"07:05"}` {
		t.Fatalf("marshal: %s", b)
	}
	for _, bad := range []string{`{"C":"7"}`, `{"C":"25:00"}`, `{"C":420}`} {
		if json.Unmarshal([]byte(bad), &v) == nil {
			t.Errorf("expected error for %s", bad)
		}
	}
}

func TestParseWeekdays(t *testing.T) {
	got, err := ParseWeekdays("금, 월 수 월")
	if err != nil || WeekdaysLabel(got) != "월·수·금" {
		t.Fatalf("ParseWeekdays = %v %v", got, err)
	}
	if got, _ := ParseWeekdays("월화수목금"); WeekdaysLabel(got) != "평일" {
		t.Fatalf("weekdays label = %s", WeekdaysLabel(got))
	}
	if got, _ := ParseWeekdays("일월화수목금토"); WeekdaysLabel(got) != "매일" {
		t.Fatalf("everyday label = %s", WeekdaysLabel(got))
	}
	for _, bad := range []string{"", " , ", "월요일", "mon"} {
		if _, err := ParseWeekdays(bad); err == nil {
			t.Errorf("ParseWeekdays(%q): expected error", bad)
		}
	}
}

func TestParseClockShortHour(t *testing.T) {
	if c, err := ParseClock("7:05"); err != nil || c != 7*60+5 {
		t.Fatalf("ParseClock(7:05) = %v %v", c, err)
	}
}

func TestMessage(t *testing.T) {
	if got := Message("146", "강남역", 3, 0); got != "🚌 146번이 강남역 3정거장 전이에요." {
		t.Fatal(got)
	}
}

func TestRouteLabel(t *testing.T) {
	// 실제 노선명(getBusRouteList busRouteNm, 2026-12-22)
	for in, want := range map[string]string{
		"146": "146번", "N6000": "N6000번", "강남06-1": "강남06-1번", "서울02출근": "서울02출근번",
		"9303하남": "9303번 (하남)", "2000-1남양주": "2000-1번 (남양주)", "1000인천": "1000번 (인천)",
		"1007(예약)화성": "1007번 (예약 화성)", "8442출근": "8442번 (출근)", "5522A난곡": "5522A번 (난곡)",
		"G1003화성": "G1003번 (화성)", "M4403(예약)화성": "M4403번 (예약 화성)", "P9201(퇴근)용인": "P9201번 (퇴근 용인)",
		"1101N용인": "1101N번 (용인)", "5001-1A용인": "5001-1A번 (용인)", "새벽A741": "새벽A741번", "0411": "0411번",
	} {
		if got := RouteLabel(in); got != want {
			t.Errorf("RouteLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMessageVariants(t *testing.T) {
	for _, tc := range []struct {
		route string
		stops int
		min   int
		want  string
	}{
		{"146", 3, 5, "🚌 146번이 강남역9번출구 3정거장 전이에요(약 5분)."},
		{"146", 2, 0, "🚌 146번이 강남역9번출구 2정거장 전이에요."},
		{"9303하남", 1, 2, "🚌 9303번 (하남)이 강남역9번출구에 곧 도착해요(약 2분)."},
		{"146", 0, 0, "🚌 146번이 강남역9번출구에 곧 도착해요."},
	} {
		if got := Message(tc.route, "강남역9번출구", tc.stops, tc.min); got != tc.want {
			t.Errorf("Message(%s,%d,%d) = %q, want %q", tc.route, tc.stops, tc.min, got, tc.want)
		}
	}
}

func TestNowMessage(t *testing.T) {
	bus := func(route string, stops, minutes int) Arrival {
		return Arrival{RouteNo: route, VehicleID: "V", RemainingStops: stops, Minutes: minutes}
	}
	for _, tc := range []struct {
		name string
		in   []Arrival
		want string
	}{
		{"두 대(가까운 순, 다른 노선 제외)", []Arrival{bus("146", 9, 18), bus("360", 1, 1), bus("146", 4, 7)}, "첫차 4정거장 전(약 7분), 다음 차 9정거장 전(약 18분)"},
		{"한 대, 시간 모름", []Arrival{bus("146", 4, 0)}, "첫차 4정거장 전"},
		{"곧 도착", []Arrival{bus("146", 0, 0), bus("146", 1, 2)}, "첫차 곧 도착, 다음 차 곧 도착(약 2분)"},
		{"없음", []Arrival{bus("360", 1, 1)}, "지금 오고 있는 버스가 없어요."},
	} {
		if got, want := NowMessage("146", "강남역10번출구", tc.in), "🚌 146번 · 강남역10번출구: "+tc.want; got != want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, want)
		}
	}
}
