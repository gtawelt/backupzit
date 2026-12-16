package scheduler

import (
	"fmt"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/schedule"
)

// english is the identity translator: the untranslated English texts that
// languages[0] of the server package renders in the original tests.
var english Translator = func(s string, args ...any) string {
	if len(args) > 0 {
		return fmt.Sprintf(s, args...)
	}
	return s
}

func TestNextRunAndDescribe(t *testing.T) {
	loc := time.Local
	now := time.Date(2026, 10, 7, 10, 30, 0, 0, loc)
	at := func(day, h, m int) time.Time { return time.Date(2026, 10, day, h, m, 0, 0, loc) }
	cases := []struct {
		name string
		s    schedule.Schedule
		next time.Time
		text string
	}{
		{"daily one time", schedule.Schedule{Kind: schedule.Daily, Times: []string{"22:00"}}, at(7, 22, 0), "Every day at 22:00"},
		{"daily several times", schedule.Schedule{Kind: schedule.Daily, Times: []string{"18:00", "8:15", "12:00"}}, at(7, 12, 0), "Every day at 08:15, 12:00, 18:00"},
		{"workdays only, already past today", schedule.Schedule{Kind: schedule.Daily, Times: []string{"07:00"}, Days: []int{5, 1, 2, 3, 4}}, at(8, 7, 0), "Mon–Fri at 07:00"},
		{"weekend", schedule.Schedule{Kind: schedule.Daily, Times: []string{"03:00"}, Days: []int{0, 6}}, at(10, 3, 0), "Sat and Sun at 03:00"},
		{"every 4 hours", schedule.Schedule{Kind: schedule.Interval, EveryMinutes: 240}, at(7, 12, 0), "Every 4 hours, every day"},
		{"every 2 hours in office hours", schedule.Schedule{Kind: schedule.Interval, EveryMinutes: 120, FromHour: 8, ToHour: 18, Days: []int{1, 2, 3, 4, 5}}, at(7, 12, 0), "Every 2 hours between 08:00 and 18:00, Mon–Fri"},
		{"every 30 minutes", schedule.Schedule{Kind: schedule.Interval, EveryMinutes: 30}, at(7, 11, 0), "Every 30 minutes, every day"},
		{"monthly", schedule.Schedule{Kind: schedule.Monthly, DayOfMonth: 1, Times: []string{"23:30"}}, time.Date(2026, 11, 1, 23, 30, 0, 0, loc), "Monthly on day 1 at 23:30"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := c.s
			if err := s.Validate(); err != nil {
				t.Fatal(err)
			}
			stored := s.Encode()
			if got := NextRun(stored, now); !got.Equal(c.next) {
				t.Errorf("next: got %v want %v", got, c.next)
			}
			if got := DescribeSchedule(stored, english); got != c.text {
				t.Errorf("describe: got %q want %q", got, c.text)
			}
		})
	}
}

func TestNextRunManualInvalidLegacy(t *testing.T) {
	now := time.Now()
	if got := NextRun("", now); !got.IsZero() {
		t.Errorf("manual: got %v want zero", got)
	}
	if got := NextRun("not a cron", now); !got.IsZero() {
		t.Errorf("invalid: got %v want zero", got)
	}
	if got := DescribeSchedule("not a cron", english); got != "invalid schedule" {
		t.Errorf("invalid describe: got %q", got)
	}
	if got := NextRun("*/5 * * * *", now); got.IsZero() {
		t.Error("legacy cron: got zero want a time")
	}
	if got := DescribeSchedule("30 22 * * 1,2,3,4,5", english); got != "Mon–Fri at 22:30" {
		t.Errorf("legacy daily cron: got %q", got)
	}
}
