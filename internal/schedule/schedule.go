// Package schedule is the backup schedule model: the friendly schedule kinds
// the console offers, their validation, storage format and next-run
// calculation. It has no knowledge of the console or its languages.
package schedule

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// Schedule kinds, as offered in the console.
const (
	Manual   = "manual"
	Daily    = "daily"    // at fixed times on selected weekdays
	Interval = "interval" // every N minutes, optionally within a time window
	Monthly  = "monthly"  // on a day of the month at a fixed time
	After    = "after"    // copy jobs: after each backup of the source job
	Chain    = "chain"    // after another job finished (a chain: database, then files)
)

// Schedule is a human-friendly backup schedule. It is stored as JSON in
// jobs.schedule and converted to cron expressions internally.
type Schedule struct {
	Kind string `json:"kind"`
	// Times are "HH:MM" (daily: all of them; monthly: the first).
	Times []string `json:"times,omitempty"`
	// Days are weekdays 0=Sunday..6=Saturday; empty means every day.
	Days []int `json:"days,omitempty"`
	// EveryMinutes is the interval for Interval (15, 30, 60, 120, ...).
	EveryMinutes int `json:"every_minutes,omitempty"`
	// From/To limit an interval schedule to a window of whole hours
	// (From inclusive, To exclusive). Both zero means all day.
	FromHour int `json:"from_hour,omitempty"`
	ToHour   int `json:"to_hour,omitempty"`
	// DayOfMonth for Monthly (1..28).
	DayOfMonth int `json:"day_of_month,omitempty"`
	// AfterJob is the job a Chain job follows; AfterAny starts it also
	// when that job failed.
	AfterJob int64 `json:"after_job,omitempty"`
	AfterAny bool  `json:"after_any,omitempty"`

	// cron holds a raw cron expression for schedules created before the
	// friendly format existed.
	cron string
}

// Parse decodes a stored schedule. Empty means manual; a value
// that is not JSON is treated as a cron expression.
func Parse(s string) (Schedule, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Schedule{Kind: Manual}, nil
	}
	if !strings.HasPrefix(s, "{") {
		if _, err := cronParser.Parse(s); err != nil {
			return Schedule{}, fmt.Errorf("invalid schedule %q: %w", s, err)
		}
		if sc, ok := dailyFromCron(s); ok {
			return sc, nil
		}
		return Schedule{Kind: "cron", cron: s}, nil
	}
	var sc Schedule
	if err := json.Unmarshal([]byte(s), &sc); err != nil {
		return Schedule{}, fmt.Errorf("invalid schedule: %w", err)
	}
	return sc, sc.Validate()
}

// dailyFromCron converts "M H * * DOW" (DOW "*" or a list of 0-6) from
// older jobs into the friendly daily form.
func dailyFromCron(expr string) (Schedule, bool) {
	f := strings.Fields(expr)
	if len(f) != 5 || f[2] != "*" || f[3] != "*" {
		return Schedule{}, false
	}
	m, err1 := strconv.Atoi(f[0])
	h, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil || m < 0 || m > 59 || h < 0 || h > 23 {
		return Schedule{}, false
	}
	sc := Schedule{Kind: Daily, Times: []string{fmt.Sprintf("%02d:%02d", h, m)}}
	if f[4] != "*" {
		for _, d := range strings.Split(f[4], ",") {
			n, err := strconv.Atoi(d)
			if err != nil || n < 0 || n > 6 {
				return Schedule{}, false
			}
			sc.Days = append(sc.Days, n)
		}
	}
	return sc, sc.Validate() == nil
}

// Encode returns the stored form ("" for manual).
func (s Schedule) Encode() string {
	if s.cron != "" {
		return s.cron
	}
	if s.Kind == Manual || s.Kind == "" {
		return ""
	}
	b, _ := json.Marshal(s)
	return string(b)
}

// ParseHM parses "HH:MM".
func ParseHM(v string) (h, m int, err error) {
	hs, ms, ok := strings.Cut(strings.TrimSpace(v), ":")
	if ok {
		h, err = strconv.Atoi(hs)
		if err == nil {
			m, err = strconv.Atoi(ms)
		}
	}
	if !ok || err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("invalid time %q (use HH:MM)", v)
	}
	return h, m, nil
}

// Validate checks the schedule and normalizes days and times.
func (s *Schedule) Validate() error {
	for _, d := range s.Days {
		if d < 0 || d > 6 {
			return fmt.Errorf("invalid weekday %d", d)
		}
	}
	sort.Ints(s.Days)
	if len(s.Days) == 7 {
		s.Days = nil
	}
	switch s.Kind {
	case Manual:
		return nil
	case After:
		s.Days, s.Times = nil, nil
		return nil
	case Chain:
		s.Days, s.Times = nil, nil
		if s.AfterJob <= 0 {
			return errors.New("choose the job to run after")
		}
		return nil
	case Daily:
		if len(s.Times) == 0 {
			return errors.New("choose at least one time")
		}
		seen := map[string]bool{}
		var times []string
		for _, t := range s.Times {
			h, m, err := ParseHM(t)
			if err != nil {
				return err
			}
			n := fmt.Sprintf("%02d:%02d", h, m)
			if !seen[n] {
				seen[n] = true
				times = append(times, n)
			}
		}
		sort.Strings(times)
		s.Times = times
	case Interval:
		if s.EveryMinutes <= 0 || (s.EveryMinutes < 60 && 60%s.EveryMinutes != 0) ||
			(s.EveryMinutes >= 60 && (s.EveryMinutes%60 != 0 || 24%(s.EveryMinutes/60) != 0)) {
			return fmt.Errorf("unsupported interval of %d minutes", s.EveryMinutes)
		}
		if s.FromHour < 0 || s.FromHour > 23 || s.ToHour < 0 || s.ToHour > 24 {
			return errors.New("invalid time window")
		}
		if s.FromHour != 0 || s.ToHour != 0 {
			if s.ToHour <= s.FromHour {
				return errors.New("the time window must end after it starts")
			}
		}
	case Monthly:
		if s.DayOfMonth < 1 || s.DayOfMonth > 28 {
			return errors.New("day of month must be between 1 and 28")
		}
		if len(s.Times) == 0 {
			return errors.New("choose a time")
		}
		h, m, err := ParseHM(s.Times[0])
		if err != nil {
			return err
		}
		s.Times = []string{fmt.Sprintf("%02d:%02d", h, m)}
		s.Days = nil
	default:
		return fmt.Errorf("unknown schedule type %q", s.Kind)
	}
	return nil
}

// DowField is the cron day-of-week field of the schedule.
func (s Schedule) DowField() string {
	if len(s.Days) == 0 {
		return "*"
	}
	parts := make([]string, len(s.Days))
	for i, d := range s.Days {
		parts[i] = strconv.Itoa(d)
	}
	return strings.Join(parts, ",")
}

// crons converts the schedule to cron expressions (one per distinct time).
func (s Schedule) crons() []string {
	if s.cron != "" {
		return []string{s.cron}
	}
	switch s.Kind {
	case Daily:
		out := make([]string, 0, len(s.Times))
		for _, t := range s.Times {
			h, m, _ := ParseHM(t)
			out = append(out, fmt.Sprintf("%d %d * * %s", m, h, s.DowField()))
		}
		return out
	case Interval:
		hours := "*"
		if s.FromHour != 0 || s.ToHour != 0 {
			hours = fmt.Sprintf("%d-%d", s.FromHour, s.ToHour-1)
		}
		if s.EveryMinutes < 60 {
			return []string{fmt.Sprintf("*/%d %s * * %s", s.EveryMinutes, hours, s.DowField())}
		}
		step := s.EveryMinutes / 60
		if hours == "*" {
			hours = "0-23"
		}
		return []string{fmt.Sprintf("0 %s/%d * * %s", hours, step, s.DowField())}
	case Monthly:
		h, m, _ := ParseHM(s.Times[0])
		return []string{fmt.Sprintf("%d %d %d * *", m, h, s.DayOfMonth)}
	}
	return nil
}

// Next returns the first run time after t, or zero for manual schedules.
// Times are wall-clock times in t's location.
//
// On daylight-saving switch days (0.71 X6) a time that does not exist (the
// clock jumps forward) runs at the first valid minute after it, and a time
// that exists twice (the clock is set back) runs once, at its first
// occurrence. Interval schedules keep their real-time spacing through the
// repeated hour when it is at least one interval long (every 15 minutes
// goes on every 15 minutes; every 2 hours does not run 02:00 twice).
func (s Schedule) Next(t time.Time) time.Time {
	var repeat time.Duration
	if s.cron == "" && s.Kind == Interval {
		repeat = time.Duration(s.EveryMinutes) * time.Minute
	}
	var next time.Time
	for _, expr := range s.crons() {
		c, err := cronParser.Parse(expr)
		if err != nil {
			continue
		}
		if n := nextWallClock(c, t, repeat); !n.IsZero() && (next.IsZero() || n.Before(next)) {
			next = n
		}
	}
	return next
}

// nextWallClock is c.Next(t) with the daylight-saving rules of Schedule.Next.
// The cron fields are matched against the wall clock as if it had no
// switches (a naive time in UTC), and each match is then placed on the real
// time line. Outside switch days this is exactly c.Next(t). repeat > 0 lets
// the second occurrence of a repeated time run when the clock was set back
// by at least that much (interval schedules).
func nextWallClock(c cron.Schedule, t time.Time, repeat time.Duration) time.Time {
	spec, ok := c.(*cron.SpecSchedule)
	if !ok {
		return c.Next(t)
	}
	loc := t.Location()
	if spec.Location != time.Local {
		loc = spec.Location // a CRON_TZ= prefix in an old cron expression
	}
	naive := *spec
	naive.Location = time.UTC
	w := naiveWall(t, loc)
	var next time.Time
	for i := 0; i < 1000 && next.IsZero(); i++ {
		if w = naive.Next(w); w.IsZero() {
			return time.Time{}
		}
		// The first occurrence only: a time that came twice runs once, and a
		// time whose first occurrence is past is the one that already ran.
		if first, _ := wallOccurrences(w, loc); first.After(t) {
			next = first
		}
	}
	if next.IsZero() {
		return next
	}
	if repeat > 0 {
		if r := repeatedRun(&naive, t, next, loc, repeat); !r.IsZero() {
			next = r
		}
	}
	return next.In(t.Location())
}

// repeatedRun returns the earliest second occurrence of a matching time after
// t and before the time before, where the clock was set back by at least
// repeat (interval schedules keep running through the repeated hour).
func repeatedRun(naive *cron.SpecSchedule, t, before time.Time, loc *time.Location, repeat time.Duration) time.Time {
	// A second occurrence needs the clock set back between t-3h and before.
	_, o1 := t.Add(-3 * time.Hour).In(loc).Zone()
	if _, o2 := before.In(loc).Zone(); o1 <= o2 {
		return time.Time{}
	}
	end := naiveWall(before, loc)
	w := naiveWall(t.Add(-3*time.Hour), loc)
	for i := 0; i < 2000; i++ {
		if w = naive.Next(w); w.IsZero() || w.After(end) {
			break
		}
		first, last := wallOccurrences(w, loc)
		if last.Sub(first) >= repeat && last.After(t) && last.Before(before) {
			return last
		}
	}
	return time.Time{}
}

// naiveWall is t's wall clock in loc as a time in UTC (no switches).
func naiveWall(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), l.Minute(), l.Second(), l.Nanosecond(), time.UTC)
}

// wallOccurrences returns the first and the last instant whose wall clock in
// loc reads w (a naive time in UTC). They differ when the clock was set back
// over w; when it jumped forward over w, both are the first valid minute
// after it.
func wallOccurrences(w time.Time, loc *time.Location) (first, last time.Time) {
	at := func(x time.Time) (time.Time, bool) {
		r := time.Date(x.Year(), x.Month(), x.Day(), x.Hour(), x.Minute(), x.Second(), x.Nanosecond(), loc)
		return r, naiveWall(r, loc).Equal(x)
	}
	r, ok := at(w)
	if !ok {
		for m := 1; m <= 4*60; m++ {
			if c, ok := at(w.Truncate(time.Minute).Add(time.Duration(m) * time.Minute)); ok {
				return c, c
			}
		}
		return r, r
	}
	first, last = r, r
	// Switches are far more than 3 hours apart; the change of the offset
	// gives the other occurrence exactly.
	_, off := r.Zone()
	if _, ob := r.Add(-3 * time.Hour).Zone(); ob > off {
		if e := r.Add(-time.Duration(ob-off) * time.Second); naiveWall(e, loc).Equal(w) {
			first = e
		}
	}
	if _, oa := r.Add(3 * time.Hour).Zone(); oa < off {
		if l := r.Add(time.Duration(off-oa) * time.Second); naiveWall(l, loc).Equal(w) {
			last = l
		}
	}
	return first, last
}

// Cron returns the raw cron expression of a schedule created before the
// friendly format existed, otherwise "".
func (s Schedule) Cron() string { return s.cron }

// IsManual reports whether the job only runs when started by hand.
func (s Schedule) IsManual() bool { return s.cron == "" && (s.Kind == Manual || s.Kind == "") }
