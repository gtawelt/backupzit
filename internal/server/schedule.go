package server

import (
	"github.com/max-zit/backupzit/internal/schedule"
	sched "github.com/max-zit/backupzit/internal/server/scheduler"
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

// describeSched returns a human readable summary in a console language,
// e.g. "Every day at 22:00". The implementation lives in
// internal/server/scheduler (Describe); l.T is its Translator.
func describeSched(l *language, s Schedule) string { return sched.Describe(l.T, s) }
