// Package scheduler holds the pure scheduling time logic extracted from
// internal/server: the next run of a stored schedule and its human
// readable description. It has no store, no clock of its own (the caller
// passes the time), and no knowledge of the console beyond the Translator
// interface for the description texts. The tick that queues due jobs stays
// in internal/server (see Scheduler there), which keeps thin wrappers with
// the old names so existing callers and tests keep working.
package scheduler

import (
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/schedule"
)

// Translator renders a description text; the server passes its
// (*language).T method value. args follow fmt conventions.
type Translator func(s string, args ...any) string

// ParseSchedule decodes a stored schedule, delegating to internal/schedule.
func ParseSchedule(s string) (schedule.Schedule, error) { return schedule.Parse(s) }

// NextRun returns the next scheduled time after t for a stored schedule,
// or zero for manual jobs and invalid schedules.
func NextRun(stored string, t time.Time) time.Time {
	s, err := ParseSchedule(stored)
	if err != nil {
		return time.Time{}
	}
	return s.Next(t)
}

// DescribeSchedule renders a stored schedule for humans in tr's language.
func DescribeSchedule(stored string, tr Translator) string {
	s, err := ParseSchedule(stored)
	if err != nil {
		return tr("invalid schedule")
	}
	return Describe(tr, s)
}

var dayNames = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}

func daysText(s schedule.Schedule, tr Translator) string {
	switch d := s.DowField(); d {
	case "*":
		return tr("every day")
	case "1,2,3,4,5":
		return tr("Mon–Fri")
	case "0,6":
		return tr("Sat and Sun")
	}
	names := make([]string, len(s.Days))
	for i, d := range s.Days {
		names[i] = tr(dayNames[d])
	}
	return tr("on %s", strings.Join(names, ", "))
}

// Describe returns a human readable summary of s in tr's language,
// e.g. "Every day at 22:00".
func Describe(tr Translator, s schedule.Schedule) string {
	if c := s.Cron(); c != "" {
		return "cron: " + c
	}
	switch s.Kind {
	case schedule.Daily:
		d := []rune(daysText(s, tr))
		return tr("%s at %s", strings.ToUpper(string(d[:1]))+string(d[1:]), strings.Join(s.Times, ", "))
	case schedule.Interval:
		var every string
		switch {
		case s.EveryMinutes < 60:
			every = tr("Every %d minutes", s.EveryMinutes)
		case s.EveryMinutes == 60:
			every = tr("Every hour")
		default:
			every = tr("Every %d hours", s.EveryMinutes/60)
		}
		if s.FromHour != 0 || s.ToHour != 0 {
			every = tr("%s between %02d:00 and %02d:00", every, s.FromHour, s.ToHour)
		}
		return every + ", " + daysText(s, tr)
	case schedule.Monthly:
		return tr("Monthly on day %d at %s", s.DayOfMonth, s.Times[0])
	case schedule.After:
		return tr("After each backup of the source job")
	case schedule.Chain:
		if s.AfterAny {
			return tr("After another job finished")
		}
		return tr("After another job succeeded")
	}
	return tr("Manual only")
}
