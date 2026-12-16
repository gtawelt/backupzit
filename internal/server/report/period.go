// Package report holds the pure reporting-period logic extracted from
// internal/server: turning a preset key (or a custom from/to range)
// into a time interval, in the server's local time. Gathering the
// runs, building a report and sending it (database, PDF, mail) stay in
// internal/server, which keeps thin wrappers with the old names so
// existing callers keep working.
package report

import (
	"errors"
	"fmt"
	"time"
)

// Period is a reporting interval [From, To).
type Period struct {
	Key   string // preset name or "custom"
	From  time.Time
	To    time.Time
	Label string
}

// Preset is one named period choice of the reports page.
type Preset struct{ Key, Name string }

// Presets are the period choices, in page order (the former
// server-internal periodPresets, verbatim).
var Presets = []Preset{
	{"today", "Today"}, {"yesterday", "Yesterday"}, {"last7", "Last 7 days"}, {"last30", "Last 30 days"},
	{"thisweek", "This week"}, {"lastweek", "Last week"}, {"thismonth", "This month"}, {"lastmonth", "Last month"},
	{"last90", "Last 90 days"}, {"custom", "Custom range"},
}

// Midnight is the start of t's day in t's location.
func Midnight(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// WeekStart is the Monday of t's week, at midnight.
func WeekStart(t time.Time) time.Time { // Monday
	d := Midnight(t)
	return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
}

// ResolvePeriod turns a preset (or "custom" with from/to dates, to
// inclusive) into a time range in the server's local time.
func ResolvePeriod(key, from, to string, now time.Time) (Period, error) {
	now = now.Local()
	today := Midnight(now)
	p := Period{Key: key}
	switch key {
	case "today":
		p.From, p.To = today, today.AddDate(0, 0, 1)
	case "", "yesterday":
		p.Key, p.From, p.To = "yesterday", today.AddDate(0, 0, -1), today
	case "last7":
		p.From, p.To = today.AddDate(0, 0, -6), today.AddDate(0, 0, 1)
	case "last30":
		p.From, p.To = today.AddDate(0, 0, -29), today.AddDate(0, 0, 1)
	case "last90":
		p.From, p.To = today.AddDate(0, 0, -89), today.AddDate(0, 0, 1)
	case "thisweek":
		p.From, p.To = WeekStart(now), today.AddDate(0, 0, 1)
	case "lastweek":
		p.To = WeekStart(now)
		p.From = p.To.AddDate(0, 0, -7)
	case "thismonth":
		p.From, p.To = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()), today.AddDate(0, 0, 1)
	case "lastmonth":
		p.To = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		p.From = p.To.AddDate(0, -1, 0)
	case "custom":
		f, err1 := time.ParseInLocation("2006-01-02", from, now.Location())
		t, err2 := time.ParseInLocation("2006-01-02", to, now.Location())
		if err1 != nil || err2 != nil {
			return p, errors.New("choose a start and end date")
		}
		if t.Before(f) {
			f, t = t, f
		}
		if t.Sub(f) > 3*366*24*time.Hour {
			return p, errors.New("a report can cover at most three years")
		}
		p.From, p.To = f, t.AddDate(0, 0, 1)
	default:
		return p, fmt.Errorf("unknown period %q", key)
	}
	last := p.To.AddDate(0, 0, -1)
	if p.From.Equal(last) {
		p.Label = p.From.Format("2006-01-02")
	} else {
		p.Label = p.From.Format("2006-01-02") + " – " + last.Format("2006-01-02")
	}
	return p, nil
}
