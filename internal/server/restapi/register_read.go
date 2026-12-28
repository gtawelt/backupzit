package restapi

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/domain/readiness"
	"github.com/max-zit/backupzit/internal/server/core"
)

// Lists that can be read page by page, and the read-only endpoints for
// restore points, the audit log, open approvals and the calendar. Each
// needs the same role as its console page.

const (
	defaultLimit = 100
	maxLimit     = 1000
	// maxCalendarDays is what the calendar page shows at most: six weeks.
	maxCalendarDays = 42
)

// page reads limit and cursor.
func page(r *http.Request) (limit int, before *core.Cursor, err error) {
	limit = defaultLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return 0, nil, apiErr(http.StatusBadRequest, "limit must be a number from 1 to %d", maxLimit)
		}
		limit = min(n, maxLimit)
	}
	if v := r.URL.Query().Get("cursor"); v != "" {
		c, ok := parseCursor(v)
		if !ok {
			return 0, nil, apiErr(http.StatusBadRequest, "invalid cursor: use the one from the Link header of the page before")
		}
		before = &c
	}
	return limit, before, nil
}

// The database keeps microseconds, so the cursor loses nothing.
func formatCursor(c core.Cursor) string {
	return base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, "%d.%d", c.At.UnixMicro(), c.ID))
}

func parseCursor(s string) (core.Cursor, bool) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	at, id, ok := strings.Cut(string(b), ".")
	us, err1 := strconv.ParseInt(at, 10, 64)
	n, err2 := strconv.ParseInt(id, 10, 64)
	// Years beyond these are no time PostgreSQL can compare with.
	if err != nil || !ok || err1 != nil || err2 != nil || us < 0 || us > 4102444800e6 || n < 0 {
		return core.Cursor{}, false
	}
	return core.Cursor{At: time.UnixMicro(us), ID: n}, true
}

// cut returns the page of a list that was read with one entry more than
// limit, and names the next page in the Link header (RFC 8288) if there is
// one. The body stays the plain list it always was.
func cut[T any](w http.ResponseWriter, r *http.Request, list []T, limit int, at func(T) core.Cursor) []T {
	if len(list) <= limit {
		return list
	}
	list = list[:limit]
	q := r.URL.Query()
	q.Set("cursor", formatCursor(at(list[limit-1])))
	w.Header().Set("Link", "<"+r.URL.Path+"?"+q.Encode()+`>; rel="next"`)
	return list
}

// queryID reads an optional ID; 0 when it is not given.
func queryID(r *http.Request, name string) (int64, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return 0, nil
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id < 1 {
		return 0, apiErr(http.StatusBadRequest, "invalid %s", name)
	}
	return id, nil
}

// queryDay reads an optional day in the console's time zone.
func queryDay(r *http.Request, name string) (time.Time, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return time.Time{}, nil
	}
	t, err := time.ParseInLocation("2006-01-02", v, time.Local)
	if err != nil {
		return time.Time{}, apiErr(http.StatusBadRequest, "%s must be a day like 2026-01-31", name)
	}
	return t, nil
}

type restorePointJSON struct {
	RunID      int64      `json:"run_id"`
	Kind       string     `json:"kind"`
	Status     string     `json:"status"`
	AgentID    int64      `json:"agent_id"`
	Agent      string     `json:"agent"`
	JobID      *int64     `json:"job_id"`
	Job        string     `json:"job"`
	TargetID   *int64     `json:"target_id"`
	Target     string     `json:"target"`
	Copy       bool       `json:"copy"`
	Snapshot   string     `json:"snapshot"`
	SizeBytes  uint64     `json:"size_bytes"`
	QueuedAt   time.Time  `json:"queued_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Suspicious string     `json:"suspicious,omitempty"`
}

type auditJSON struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"at"`
	User   string    `json:"user"`
	Action string    `json:"action"`
	Detail string    `json:"detail"`
	Remote string    `json:"remote"`
}

type approvalJSON struct {
	ID          int64     `json:"id"`
	Action      string    `json:"action"`
	Title       string    `json:"title"`
	ObjectID    int64     `json:"object_id"`
	Object      string    `json:"object"`
	RequestedBy string    `json:"requested_by"`
	RequestedAt time.Time `json:"requested_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type calendarJSON struct {
	Day     string    `json:"day"`
	JobID   int64     `json:"job_id"`
	Job     string    `json:"job"`
	JobKind string    `json:"job_kind"`
	Agent   string    `json:"agent"`
	First   time.Time `json:"first"`
	Last    time.Time `json:"last"`
	Runs    int       `json:"runs"`
	Planned int       `json:"planned"`
	Status  string    `json:"status,omitempty"`
}

type readinessJSON struct {
	AgentID  int64                `json:"agent_id"`
	Agent    string               `json:"agent"`
	OS       string               `json:"os"`
	State    readiness.State      `json:"state"`
	Reasons  []readiness.Reason   `json:"reasons"`
	Access   readiness.Access     `json:"access"`
	Backup   *readinessBackupJSON `json:"backup"`
	TestedAt *time.Time           `json:"tested_at"`
}

type readinessBackupJSON struct {
	RunID    int64     `json:"run_id"`
	Kind     string    `json:"kind"`
	At       time.Time `json:"at"`
	JobID    *int64    `json:"job_id"`
	TargetID int64     `json:"target_id"`
	Target   string    `json:"target"`
}

func registerRead(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/recovery-readiness", d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		list, err := d.Store.RecoveryReadiness(r.Context())
		if err != nil {
			return nil, err
		}
		out := []readinessJSON{}
		for _, m := range list {
			x := readinessJSON{AgentID: m.AgentID, Agent: m.Agent, OS: m.System, State: m.State, Reasons: append([]readiness.Reason{}, m.Reasons...),
				Access: m.Access, TestedAt: m.TestedAt}
			if b := m.Backup; b != nil {
				x.Backup = &readinessBackupJSON{RunID: b.RunID, Kind: b.Kind, At: b.At, JobID: b.JobID, TargetID: b.TargetID, Target: b.Target}
			}
			out = append(out, x)
		}
		return out, nil
	}))
	mux.HandleFunc("GET /api/v1/restore-points", d.Gate(core.PermRestore, func(w http.ResponseWriter, r *http.Request) (any, error) {
		limit, before, err := page(r)
		if err != nil {
			return nil, err
		}
		job, err := queryID(r, "job")
		if err != nil {
			return nil, err
		}
		agent, err := queryID(r, "agent")
		if err != nil {
			return nil, err
		}
		list, err := d.Store.RestorePoints(r.Context(), core.RestorePointFilter{JobID: job, AgentID: agent, Limit: limit + 1, Before: before})
		if err != nil {
			return nil, err
		}
		out := []restorePointJSON{}
		for _, p := range cut(w, r, list, limit, func(p core.RestorePoint) core.Cursor { return core.Cursor{At: p.Run.QueuedAt, ID: p.Run.ID} }) {
			x := p.Run
			out = append(out, restorePointJSON{RunID: x.ID, Kind: x.Kind, Status: x.Status, AgentID: x.AgentID, Agent: x.Hostname, JobID: x.JobID, Job: deref(x.JobName),
				TargetID: p.TargetID, Target: p.Target, Copy: p.Copy, Snapshot: x.SnapshotID, SizeBytes: p.Size,
				QueuedAt: x.QueuedAt, FinishedAt: x.FinishedAt, Suspicious: x.Anomaly})
		}
		return out, nil
	}))
	mux.HandleFunc("GET /api/v1/audit", d.Gate(core.PermUsers, func(w http.ResponseWriter, r *http.Request) (any, error) {
		limit, before, err := page(r)
		if err != nil {
			return nil, err
		}
		from, err := queryDay(r, "from")
		if err != nil {
			return nil, err
		}
		to, err := queryDay(r, "to")
		if err != nil {
			return nil, err
		}
		if !to.IsZero() {
			to = to.AddDate(0, 0, 1) // its whole day
		}
		q := r.URL.Query()
		list, err := d.Store.Audit(r.Context(), core.AuditFilter{User: q.Get("user"), Action: q.Get("action"), Since: from, Until: to, Limit: limit + 1, Before: before})
		if err != nil {
			return nil, err
		}
		out := []auditJSON{}
		for _, a := range cut(w, r, list, limit, func(a core.AuditEntry) core.Cursor { return core.Cursor{At: a.At, ID: a.ID} }) {
			out = append(out, auditJSON{ID: a.ID, At: a.At, User: a.Username, Action: a.Action, Detail: a.Detail, Remote: a.Remote})
		}
		return out, nil
	}))
	mux.HandleFunc("GET /api/v1/approvals", d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		list, err := d.Store.OpenApprovals(r.Context())
		if err != nil {
			return nil, err
		}
		out := []approvalJSON{}
		for _, a := range list {
			out = append(out, approvalJSON{ID: a.ID, Action: a.Action, Title: a.Title, ObjectID: a.ObjectID, Object: a.ObjectName,
				RequestedBy: a.RequestedBy, RequestedAt: a.RequestedAt, ExpiresAt: a.ExpiresAt})
		}
		return out, nil
	}))
	mux.HandleFunc("GET /api/v1/calendar", d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		from, err := queryDay(r, "from")
		if err != nil {
			return nil, err
		}
		to, err := queryDay(r, "to")
		if err != nil {
			return nil, err
		}
		agent, err := queryID(r, "agent")
		if err != nil {
			return nil, err
		}
		if from.IsZero() {
			now := d.Clock().Local()
			from = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
		}
		if to.IsZero() {
			to = from.AddDate(0, 0, 30)
		}
		if to.Before(from) || to.After(from.AddDate(0, 0, maxCalendarDays-1)) {
			return nil, apiErr(http.StatusBadRequest, "to must be from or later, for at most %d days", maxCalendarDays)
		}
		list, err := d.Store.Calendar(r.Context(), from, to.AddDate(0, 0, 1), agent)
		if err != nil {
			return nil, err
		}
		out := []calendarJSON{}
		for _, e := range list {
			out = append(out, calendarJSON{Day: e.Day.Format("2006-01-02"), JobID: e.JobID, Job: e.Job, JobKind: e.JobKind, Agent: e.Hostname,
				First: e.First, Last: e.Last, Runs: e.Count, Planned: e.Planned, Status: e.Status})
		}
		return out, nil
	}))
}
