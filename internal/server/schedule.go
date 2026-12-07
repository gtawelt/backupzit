package server

import (
	"strings"

	"github.com/max-zit/backupzit/internal/schedule"
)

// The schedule model lives in internal/schedule; the console only adds the
// translated description.
type Schedule = schedule.Schedule

const (
	SchedManual   = schedule.Manual
	SchedDaily    = schedule.Daily
	SchedInterval = schedule.Interval
	SchedMonthly  = schedule.Monthly
	SchedAfter    = schedule.After
	SchedChain    = schedule.Chain
)

// ParseSchedule decodes a stored schedule. Empty means manual; a value
// that is not JSON is treated as a cron expression.
func ParseSchedule(s string) (Schedule, error) { return schedule.Parse(s) }

func parseHM(v string) (h, m int, err error) { return schedule.ParseHM(v) }

var dayNames = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}

func daysText(s Schedule, l *language) string {
	switch d := s.DowField(); d {
	case "*":
		return l.T("every day")
	case "1,2,3,4,5":
		return l.T("Mon–Fri")
	case "0,6":
		return l.T("Sat and Sun")
	}
	names := make([]string, len(s.Days))
	for i, d := range s.Days {
		names[i] = l.T(dayNames[d])
	}
	return l.T("on %s", strings.Join(names, ", "))
}

// describeSched returns a human readable summary in a console language,
// e.g. "Every day at 22:00".
func describeSched(l *language, s Schedule) string {
	if c := s.Cron(); c != "" {
		return "cron: " + c
	}
	switch s.Kind {
	case SchedDaily:
		d := []rune(daysText(s, l))
		return l.T("%s at %s", strings.ToUpper(string(d[:1]))+string(d[1:]), strings.Join(s.Times, ", "))
	case SchedInterval:
		var every string
		switch {
		case s.EveryMinutes < 60:
			every = l.T("Every %d minutes", s.EveryMinutes)
		case s.EveryMinutes == 60:
			every = l.T("Every hour")
		default:
			every = l.T("Every %d hours", s.EveryMinutes/60)
		}
		if s.FromHour != 0 || s.ToHour != 0 {
			every = l.T("%s between %02d:00 and %02d:00", every, s.FromHour, s.ToHour)
		}
		return every + ", " + daysText(s, l)
	case SchedMonthly:
		return l.T("Monthly on day %d at %s", s.DayOfMonth, s.Times[0])
	case SchedAfter:
		return l.T("After each backup of the source job")
	case SchedChain:
		if s.AfterAny {
			return l.T("After another job finished")
		}
		return l.T("After another job succeeded")
	}
	return l.T("Manual only")
}
