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
		{Arrival{"146", "V1", 3}, true}, // 경계 포함
		{Arrival{"146", "V1", 0}, true},
		{Arrival{"146", "V1", 4}, false},
		{Arrival{"360", "V1", 1}, false}, // 다른 노선
		{Arrival{"146", "", 1}, false},   // 차량 ID 없으면 멱등 키를 못 만든다
		{Arrival{"146", "V1", -1}, false},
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
	if got := Message("146", "강남역", 3); got != "🚌 146번이 강남역 3정거장 전이에요." {
		t.Fatal(got)
	}
}
