package server

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/max-zit/backupzit/internal/api"
)

// CalEntry is one job on one calendar day: planned runs (future) or
// finished runs (past).
type CalEntry struct {
	JobID    int64
	JobName  string
	Hostname string
	First    time.Time
	Last     time.Time
	Count    int
	Planned  bool
	Status   string // past: worst status of the day
	Kind     string
	// JobKind is the job's kind; Kind is the run's for runs that started.
	JobKind string
	// ToCome counts the planned runs in Count.
	ToCome int
}

func (e CalEntry) TimeLabel() string {
	if e.Count > 1 {
		return fmt.Sprintf("%s–%s ×%d", e.First.Format("15:04"), e.Last.Format("15:04"), e.Count)
	}
	return e.First.Format("15:04")
}

// KindLabel names what the job backs up (planned entries carry the job
// kind, past ones the run kind), for the agenda.
func (e CalEntry) KindLabel() string {
	if t := jobKindTitle(e.Kind); t != "" {
		return t
	}
	if t := kindTitleEN(e.Kind); t != "" {
		return t
	}
	return e.Kind
}

type CalDay struct {
	Date    time.Time
	InMonth bool
	Today   bool
	Past    bool
	Entries []CalEntry
}

type calendarData struct {
	Month      time.Time
	Prev, Next string
	Weeks      [][]CalDay
	Upcoming   []CalEntry
	Agents     []Agent
	AgentID    int64
	Planned    int
}

var statusRank = map[string]int{api.StatusSuccess: 1, api.StatusWarning: 2, api.StatusFailed: 3, api.StatusRunning: 0, api.StatusQueued: 0}

func (s *Server) handleCalendar(w http.ResponseWriter, r *http.Request, user string) {
	now := time.Now()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
	if m, err := time.ParseInLocation("2006-01", r.URL.Query().Get("month"), time.Local); err == nil {
		month = m
	}
	agentID, _ := strconv.ParseInt(r.URL.Query().Get("agent"), 10, 64)
	ctx := r.Context()
	jobs, err := s.store.ListJobs(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	agents, err := s.store.ListAgents(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	// The grid covers whole weeks, Monday first.
	start := weekStart(month)
	end := weekStart(month.AddDate(0, 1, 0).AddDate(0, 0, -1)).AddDate(0, 0, 7)
	today := midnight(now)

	list, err := s.calendarEntries(ctx, jobs, start, end, now, agentID)
	if err != nil {
		s.serverError(w, err)
		return
	}
	planned := 0
	byDay := map[string][]CalEntry{}
	for _, e := range list {
		planned += e.ToCome
		day := e.First.Format("2006-01-02")
		byDay[day] = append(byDay[day], e)
	}
	// The agenda: every start of the next seven days.
	var upcoming []CalEntry
	for _, j := range jobs {
		if len(upcoming) >= 500 {
			break
		}
		eachPlanned(j, agentID, maxTime(start, now), now.AddDate(0, 0, 7), func(t time.Time) {
			if len(upcoming) < 500 {
				upcoming = append(upcoming, CalEntry{JobID: j.ID, JobName: j.Name, Hostname: j.Hostname, Planned: true, Kind: j.Kind, First: t, Last: t, Count: 1})
			}
		})
	}
	sort.Slice(upcoming, func(a, b int) bool { return upcoming[a].First.Before(upcoming[b].First) })
	if len(upcoming) > 40 {
		upcoming = upcoming[:40]
	}

	var weeks [][]CalDay
	for d := start; d.Before(end); d = d.AddDate(0, 0, 7) {
		var week []CalDay
		for i := 0; i < 7; i++ {
			day := d.AddDate(0, 0, i)
			week = append(week, CalDay{Date: day, InMonth: day.Month() == month.Month(), Today: day.Equal(today),
				Past: day.Before(today), Entries: byDay[day.Format("2006-01-02")]})
		}
		weeks = append(weeks, week)
	}
	data := calendarData{Month: month, Weeks: weeks, Upcoming: upcoming, Agents: agents, AgentID: agentID, Planned: planned,
		Prev: month.AddDate(0, -1, 0).Format("2006-01"), Next: month.AddDate(0, 1, 0).Format("2006-01")}
	s.render(w, r, "calendar", pageData{Title: "Calendar", Nav: "calendar", User: user, Data: data})
}

// eachPlanned calls f for every start the job's schedule has after from and
// before until, at most 5000.
func eachPlanned(j Job, agentID int64, from, until time.Time, f func(time.Time)) {
	if !j.Enabled || (agentID != 0 && j.AgentID != agentID) {
		return
	}
	t := from
	for n := 0; n < 5000; n++ {
		t = NextRun(j.Schedule, t)
		if t.IsZero() || !t.Before(until) {
			return
		}
		f(t)
	}
}

// calendarEntries are the jobs of each day from start up to end: what ran,
// and what the schedules will start after now. Sorted by time; for the
// calendar page and the REST API.
func (s *Server) calendarEntries(ctx context.Context, jobs []Job, start, end, now time.Time, agentID int64) ([]CalEntry, error) {
	type key struct {
		day string
		job int64
	}
	entries := map[key]*CalEntry{}
	add := func(t time.Time, e CalEntry) {
		k := key{t.Format("2006-01-02"), e.JobID}
		x := entries[k]
		if x == nil {
			e.First, e.Last, e.Count = t, t, 1
			entries[k] = &e
			return
		}
		x.Count++
		x.ToCome += e.ToCome
		if t.Before(x.First) {
			x.First = t
		}
		if t.After(x.Last) {
			x.Last = t
		}
		if statusRank[e.Status] > statusRank[x.Status] {
			x.Status = e.Status
		}
	}
	jobKind := map[int64]string{}
	for _, j := range jobs {
		jobKind[j.ID] = j.Kind
	}

	// Past: what actually ran.
	if start.Before(now) {
		// By when they started, with those still running (reports count the
		// finished ones).
		runs, err := s.store.ListRuns(ctx, RunFilter{Since: start, Until: minTime(end, now), AgentID: agentID, Limit: 50000})
		if err != nil {
			return nil, err
		}
		for _, run := range runs {
			if !(isBackupKind(run.Kind) || run.Kind == api.KindCopy) || run.JobID == nil {
				continue
			}
			add(run.QueuedAt.Local(), CalEntry{JobID: *run.JobID, JobName: deref(run.JobName), Hostname: run.Hostname, Status: run.Status, Kind: run.Kind, JobKind: jobKind[*run.JobID]})
		}
	}
	// Future: what the schedules will start.
	for _, j := range jobs {
		eachPlanned(j, agentID, maxTime(start, now), end, func(t time.Time) {
			add(t.Local(), CalEntry{JobID: j.ID, JobName: j.Name, Hostname: j.Hostname, Planned: true, Kind: j.Kind, JobKind: j.Kind, ToCome: 1})
		})
	}
	out := make([]CalEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, *e)
	}
	sort.Slice(out, func(a, b int) bool {
		if !out[a].First.Equal(out[b].First) {
			return out[a].First.Before(out[b].First)
		}
		return out[a].JobID < out[b].JobID
	})
	return out, nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
