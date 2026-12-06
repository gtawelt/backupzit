package schedule

import (
	"testing"
	"time"
)

func TestNextDailyAndInterval(t *testing.T) {
	base := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC) // a Monday
	cases := []struct {
		name string
		s    Schedule
		want time.Time
	}{
		{"daily, earliest next", Schedule{Kind: Daily, Times: []string{"18:00", "8:15", "12:00"}}, time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)},
		{"workdays only, past today", Schedule{Kind: Daily, Times: []string{"07:00"}, Days: []int{5, 1, 2, 3, 4}}, time.Date(2026, 10, 6, 7, 0, 0, 0, time.UTC)},
		{"every 2 hours", Schedule{Kind: Interval, EveryMinutes: 120}, time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)},
		{"monthly", Schedule{Kind: Monthly, DayOfMonth: 15, Times: []string{"03:30"}}, time.Date(2026, 10, 15, 3, 30, 0, 0, time.UTC)},
	}
	for _, c := range cases {
		if err := c.s.Validate(); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := c.s.Next(base); !got.Equal(c.want) {
			t.Errorf("%s: next = %v, want %v", c.name, got, c.want)
		}
	}
	if !(Schedule{Kind: Manual}).Next(base).IsZero() {
		t.Error("manual schedules have no next run")
	}
}

func TestEncodeParseRoundTripAndLegacy(t *testing.T) {
	s := Schedule{Kind: Daily, Times: []string{"22:30"}, Days: []int{1, 2, 3, 4, 5}}
	back, err := Parse(s.Encode())
	if err != nil || back.Encode() != s.Encode() {
		t.Fatalf("round trip: %+v %v", back, err)
	}
	d, err := Parse("30 22 * * 1,2,3,4,5")
	if err != nil || d.Kind != Daily || d.Times[0] != "22:30" {
		t.Errorf("legacy daily cron: %+v %v", d, err)
	}
	raw, err := Parse("0 3 1 * *")
	if err != nil || raw.Cron() != "0 3 1 * *" || raw.IsManual() {
		t.Errorf("legacy cron: %+v %v", raw, err)
	}
	if m, err := Parse(""); err != nil || !m.IsManual() {
		t.Errorf("empty is manual: %+v %v", m, err)
	}
}

func TestValidateRejects(t *testing.T) {
	for _, s := range []Schedule{
		{Kind: Daily},
		{Kind: Daily, Times: []string{"25:00"}},
		{Kind: Interval, EveryMinutes: 7},
		{Kind: Interval, EveryMinutes: 60, FromHour: 10, ToHour: 8},
		{Kind: Monthly, DayOfMonth: 31, Times: []string{"01:00"}},
		{Kind: Chain},
		{Kind: "bogus"},
		{Kind: Daily, Times: []string{"01:00"}, Days: []int{7}},
	} {
		if err := s.Validate(); err == nil {
			t.Errorf("%+v should be invalid", s)
		}
	}
}
