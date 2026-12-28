// Package restapi is the REST API of the console server as a handler
// subpackage (phase 05, plan 05-07). It talks to the data only through
// the service core (internal/server/core, D-11): no server, repo or
// backend imports. The permission gate stays with the server — Deps.Gate
// wraps every handler with the same s.api(Perm...) check as before, so
// token authentication, the login guard and the 2FA/LDAP rules are
// unchanged. The server wires Deps in its restapi adapter.
package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/max-zit/backupzit/internal/server/core"
)

// Handler is a REST handler: the value to encode as JSON, or an error
// (Error for a status and message, core.ErrNotFound / core.ErrRunActive
// for the gate's fixed answers).
type Handler func(w http.ResponseWriter, r *http.Request) (any, error)

// Error is a handler error carrying its HTTP status (the gate turns it
// into the server's apiError).
type Error struct {
	Code int
	Msg  string
	// Cause is the error Msg came from, if any: when it is a failure of the
	// database, the gate answers 500 without its text.
	Cause error
}

func (e Error) Error() string { return e.Msg }
func (e Error) Unwrap() error { return e.Cause }

// refused answers code with the text of err, which says why the console
// refused the request.
func refused(code int, err error) error {
	return Error{Code: code, Msg: err.Error(), Cause: err}
}

func apiErr(code int, format string, a ...any) error {
	return Error{Code: code, Msg: fmt.Sprintf(format, a...)}
}

func pathInt(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		return 0, apiErr(http.StatusBadRequest, "invalid %s", name)
	}
	return id, nil
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// Deps wires the REST handlers to the service core and the server-side
// services they must not import (gate, audit, clock, coverage, progress,
// report, metrics, storage usage, console-config check).
type Deps struct {
	Store     *core.Store
	Gate      func(perm core.Perm, h Handler) http.HandlerFunc
	Audit     func(r *http.Request, action, format string, args ...any)
	Clock     func() time.Time
	Version   string
	SourceURL func(version string) string

	Coverage     func(ctx context.Context) map[int64]*core.JobCoverage
	LastTests    func(ctx context.Context) (map[int64]*core.LastTest, error)
	Progress     func(ctx context.Context, runID int64) *Progress
	CanCommands  func(r *http.Request) bool
	CancelRun    func(r *http.Request, id int64) (queued bool, conflict bool, err error)
	Report       func(r *http.Request) (*core.Report, error)
	FourEyes     func(ctx context.Context) bool
	StorageUsage func(ctx context.Context, now time.Time) (map[int64]*core.TargetUsage, error)
	MetricsText  func(ctx context.Context, now time.Time) (string, error)
	OpenAPI      http.HandlerFunc
	RestoreAgent func(ctx context.Context, runID int64) int64
	// SignInRestore reports a backup whose restore to the original location
	// needs a sign-in in the console (Microsoft 365).
	SignInRestore func(ctx context.Context, runID int64) (bool, error)
	CheckConsole  func(r *http.Request, runID int64, paths []string) error
	// CheckDestination refuses restores onto the console's own computer for
	// users who may not read the console's configuration.
	CheckDestination func(r *http.Request, runID, agentID int64) error
	Describe         func(stored string) string
	NextScheduled    func(stored string, t time.Time) time.Time
}

// JSON shapes (stable field names, independent of the core DTOs).

type agentJSON struct {
	ID       int64  `json:"id"`
	Hostname string `json:"hostname"`
	// Name is the name shown in the console (display name, else hostname).
	Name        string     `json:"name"`
	DisplayName string     `json:"display_name"`
	Tags        []string   `json:"tags"`
	OS          string     `json:"os"`
	Version     string     `json:"version"`
	Online      bool       `json:"online"`
	LastSeen    *time.Time `json:"last_seen"`
	Recovery    bool       `json:"recovery"`
	LocalIPs    []string   `json:"local_ips"`
	SeenFrom    string     `json:"seen_from"`
	Enrolled    time.Time  `json:"enrolled"`
	MaxRuns     int        `json:"max_runs"`
	// Missing: not seen for longer than MissingAfterMinutes, the agent's
	// own threshold (15 by default, 0 never; #84). Status.ok counts these.
	Missing             bool `json:"missing"`
	MissingAfterMinutes int  `json:"missing_after_minutes"`
	// UserMode: a Linux agent run without root (#161).
	UserMode bool `json:"user_mode"`
}

type jobJSON struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	Kind         string     `json:"kind"`
	AgentID      int64      `json:"agent_id"`
	Agent        string     `json:"agent"`
	TargetID     int64      `json:"target_id"`
	Target       string     `json:"target"`
	Enabled      bool       `json:"enabled"`
	Schedule     string     `json:"schedule"`
	NextRun      *time.Time `json:"next_run"`
	LastStatus   string     `json:"last_status"`
	LastFinished *time.Time `json:"last_finished"`
	Paths        []string   `json:"paths,omitempty"`
	SourceJobID  *int64     `json:"source_job_id,omitempty"`
	// RetentionPaused: retention is paused after a suspicious backup (of a
	// copy job: also while its source job's is); the job's backups remove
	// nothing until someone reviews it in the console.
	RetentionPaused bool `json:"retention_paused"`
	// RPO: the objective in hours, whether it is met and the newest good
	// backup.
	RPOHours       int        `json:"rpo_hours,omitempty"`
	RPOMet         *bool      `json:"rpo_met,omitempty"`
	LastGoodBackup *time.Time `json:"last_good_backup,omitempty"`
	// LastTest is the newest finished restore test of the job (null: never
	// tested), for "restore tested within N days" in FullZit (0.79).
	LastTest *core.LastTest `json:"last_test"`
}

type runJSON struct {
	ID   int64  `json:"id"`
	Kind string `json:"kind"`
	// Category groups the kinds: backup, restore_test, check, restore or
	// other (0.79).
	Category   string          `json:"category"`
	Status     string          `json:"status"`
	Trigger    string          `json:"trigger"`
	AgentID    int64           `json:"agent_id"`
	Agent      string          `json:"agent"`
	JobID      *int64          `json:"job_id"`
	Job        string          `json:"job"`
	QueuedAt   time.Time       `json:"queued_at"`
	StartedAt  *time.Time      `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at"`
	DurationS  int             `json:"duration_s"`
	Snapshot   string          `json:"snapshot,omitempty"`
	Message    string          `json:"message,omitempty"`
	Errors     []string        `json:"errors,omitempty"`
	Stats      json.RawMessage `json:"stats,omitempty"`
	Suspicious string          `json:"suspicious,omitempty"`
	Expired    bool            `json:"expired"`
	// Commands: outcome and output of the commands before and after a backup.
	Commands json.RawMessage `json:"commands,omitempty"`
	// RestoredTo is the folder a restore over the API made (0.84).
	RestoredTo string `json:"restored_to,omitempty"`
	// Progress of a running run, once its agent reports it (0.72).
	Progress *Progress `json:"progress,omitempty"`
}

// Progress is how far a running run is: the same figures as the run page.
type Progress struct {
	Stage string `json:"stage"`
	// Unit is what done and total count: bytes, or packs for a data check
	// or repair; total is left out while not known.
	Unit    string `json:"unit"`
	Done    uint64 `json:"done"`
	Total   uint64 `json:"total,omitempty"`
	Percent *int   `json:"percent,omitempty"`
	// Estimated: percent and seconds_left of a file backup are estimated
	// from its previous backup.
	Estimated bool `json:"estimated,omitempty"`
	// Count is the files done so far (items for Microsoft 365, count_unit).
	Count     uint64 `json:"count,omitempty"`
	CountUnit string `json:"count_unit,omitempty"`
	// SpeedPerS is unit per second over the last minutes.
	SpeedPerS   uint64 `json:"speed_per_s,omitempty"`
	SecondsLeft *int64 `json:"seconds_left,omitempty"`
	// Step is the agent's own step name ("locks", "copy-plan", "copy") with
	// its count; vm, vms_done and vms_total for VM backups.
	Step      string `json:"step,omitempty"`
	StepDone  uint64 `json:"step_done,omitempty"`
	StepTotal uint64 `json:"step_total,omitempty"`
	VM        string `json:"vm,omitempty"`
	VMsDone   int    `json:"vms_done,omitempty"`
	VMsTotal  int    `json:"vms_total,omitempty"`
	// StalledMinutes: a copy has moved no data for this long while its
	// agent still reports.
	StalledMinutes int       `json:"stalled_minutes,omitempty"`
	ReportedAt     time.Time `json:"reported_at"`
}

func toAgentJSON(a core.Agent) agentJSON {
	tags := a.Tags
	if tags == nil {
		tags = []string{}
	}
	return agentJSON{ID: a.ID, Hostname: a.Hostname, Name: a.Name(), DisplayName: a.DisplayName, Tags: tags, OS: a.OS + "/" + a.Arch, Version: a.Version, Online: a.Online(),
		LastSeen: a.LastSeen, Recovery: a.Recovery, LocalIPs: a.LocalIPs, SeenFrom: a.RemoteAddr, Enrolled: a.EnrolledAt, MaxRuns: max(a.MaxRuns, 1),
		Missing: a.Missing(time.Now()), MissingAfterMinutes: int(a.MissingThreshold() / time.Minute), UserMode: a.UserMode}
}

func (d Deps) toJobJSON(j core.Job) jobJSON {
	x := jobJSON{ID: j.ID, Name: j.Name, Kind: j.Kind, AgentID: j.AgentID, Agent: j.Hostname, TargetID: j.TargetID, Target: j.TargetName,
		Enabled: j.Enabled, Schedule: d.Describe(j.Schedule), LastStatus: deref(j.LastStatus), LastFinished: j.LastFinished,
		Paths: j.Paths, SourceJobID: j.SourceJobID, RetentionPaused: j.RetentionHold}
	if j.Enabled {
		if n := d.NextScheduled(j.Schedule, time.Now()); !n.IsZero() {
			x.NextRun = &n
		}
	}
	return x
}

// toRunJSON is a run for the REST API; without withCommands (a token
// whose role may not see the commands) without their output (S22).
func toRunJSON(r core.Run, withCommands bool) runJSON {
	if !withCommands {
		r = r.WithoutCommandOutput()
	}
	return runJSON{ID: r.ID, Kind: r.Kind, Category: core.RunCategory(r.Kind), Status: r.Status, Trigger: r.Trigger, AgentID: r.AgentID, Agent: r.Hostname,
		JobID: r.JobID, Job: deref(r.JobName), QueuedAt: r.QueuedAt, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
		DurationS: int(r.Duration().Seconds()), Snapshot: r.SnapshotID, Message: r.Message, Errors: r.Errors,
		Stats: r.Stats, Suspicious: r.Anomaly, Expired: r.Expired, Commands: r.Commands, RestoredTo: r.RestoredTo}
}

// withRPO adds the RPO standing of a job.
func withRPO(d Deps, x jobJSON, j core.Job, c *core.JobCoverage) jobJSON {
	hours, missed, lastGood := core.RPO(j, c, time.Now())
	x.LastGoodBackup = lastGood
	if hours > 0 {
		met := !missed
		x.RPOHours, x.RPOMet = hours, &met
	}
	return x
}

// Register wires every REST route on mux, each behind its permission
// gate (Deps.Gate).
func Register(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/status", d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		sum, err := d.Store.Summary(r.Context())
		if err != nil {
			return nil, err
		}
		// agents_online stays the factual count; ok depends on the agents
		// that count as missing, each by its own threshold (#84).
		agents, err := d.Store.ListAgents(r.Context())
		missing := core.MissingAgents(agents, d.Clock())
		return map[string]any{"version": d.Version, "source_url": d.SourceURL(d.Version), "agents": sum.Agents, "agents_online": sum.AgentsOnline, "agents_missing": missing, "jobs": sum.Jobs,
			"storage_targets": sum.Targets, "runs_24h": sum.Runs24h, "failed_24h": sum.Failed24h, "warnings_24h": sum.Warning24h,
			"active_runs": sum.Running, "suspicious_unreviewed": sum.Suspicious,
			"ok": sum.Failed24h == 0 && sum.Suspicious == 0 && missing == 0}, err
	}))
	mux.HandleFunc("GET /api/v1/agents", d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		list, err := d.Store.ListAgents(r.Context())
		out := []agentJSON{}
		for _, a := range list {
			out = append(out, toAgentJSON(a))
		}
		return out, err
	}))
	mux.HandleFunc("GET /api/v1/jobs", d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		list, err := d.Store.ListJobs(r.Context())
		cov := d.Coverage(r.Context())
		tests, terr := d.LastTests(r.Context())
		if terr != nil {
			return nil, terr
		}
		held := map[int64]bool{}
		for _, j := range list {
			held[j.ID] = j.RetentionHold
		}
		out := []jobJSON{}
		for _, j := range list {
			x := d.toJobJSON(j)
			x.RetentionPaused = x.RetentionPaused || j.Kind == core.JobCopy && j.SourceJobID != nil && held[*j.SourceJobID]
			x.LastTest = tests[j.ID]
			out = append(out, withRPO(d, x, j, cov[j.ID]))
		}
		return out, err
	}))
	mux.HandleFunc("GET /api/v1/jobs/{id}", d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathInt(r, "id")
		if err != nil {
			return nil, err
		}
		j, err := d.Store.GetJob(r.Context(), id)
		if err != nil {
			return nil, err
		}
		x := d.toJobJSON(j)
		if j.Kind == core.JobCopy && j.SourceJobID != nil {
			if src, err := d.Store.GetJob(r.Context(), *j.SourceJobID); err == nil && src.RetentionHold {
				x.RetentionPaused = true
			}
		}
		tests, err := d.LastTests(r.Context())
		if err != nil {
			return nil, err
		}
		x.LastTest = tests[j.ID]
		return withRPO(d, x, j, d.Coverage(r.Context())[j.ID]), nil
	}))
	mux.HandleFunc("POST /api/v1/jobs/{id}/run", d.Gate(core.PermRun, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathInt(r, "id")
		if err != nil {
			return nil, err
		}
		if _, err := d.Store.GetJob(r.Context(), id); err != nil {
			return nil, err
		}
		// chain=false runs the job only: the jobs chained after it do not
		// follow this backup (#165).
		queue, note := d.Store.QueueBackup, ""
		if v := r.URL.Query().Get("chain"); v != "" {
			chain, err := strconv.ParseBool(v)
			if err != nil {
				return nil, apiErr(http.StatusBadRequest, "chain must be true or false")
			}
			if !chain {
				queue, note = d.Store.QueueBackupOnly, ", without the chained jobs"
			}
		}
		rid, err := queue(r.Context(), id, "api")
		if err != nil {
			return nil, err
		}
		d.Audit(r, "api.job_run", "job %d, run %d%s", id, rid, note)
		return map[string]int64{"run_id": rid}, nil
	}))
	mux.HandleFunc("POST /api/v1/jobs/{id}/test", d.Gate(core.PermRun, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathInt(r, "id")
		if err != nil {
			return nil, err
		}
		if _, err := d.Store.GetJob(r.Context(), id); err != nil {
			return nil, err
		}
		rid, err := d.Store.QueueRestoreTest(r.Context(), id, "api")
		if err != nil && !errors.Is(err, core.ErrRunActive) && !errors.Is(err, core.ErrNotFound) {
			return nil, refused(http.StatusConflict, err)
		}
		if err != nil {
			return nil, err
		}
		d.Audit(r, "api.job_test", "job %d, run %d", id, rid)
		return map[string]int64{"run_id": rid}, nil
	}))
	// A data check of the storage with the job's backups, as "Check data"
	// on the job page.
	mux.HandleFunc("POST /api/v1/jobs/{id}/check", d.Gate(core.PermRun, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathInt(r, "id")
		if err != nil {
			return nil, err
		}
		if _, err := d.Store.GetJob(r.Context(), id); err != nil {
			return nil, err
		}
		rid, err := d.Store.QueueRepoCheck(r.Context(), id, "api")
		if err != nil {
			return nil, refused(http.StatusConflict, err)
		}
		d.Audit(r, "api.job_check", "job %d, run %d", id, rid)
		return map[string]int64{"run_id": rid}, nil
	}))
	mux.HandleFunc("GET /api/v1/runs", d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		job, _ := strconv.ParseInt(q.Get("job"), 10, 64)
		agent, _ := strconv.ParseInt(q.Get("agent"), 10, 64)
		limit, before, err := page(r)
		if err != nil {
			return nil, err
		}
		st := q.Get("status")
		if st != "" && !slices.Contains(core.RunStatuses, st) {
			return nil, apiErr(http.StatusBadRequest, "unknown status %q", st)
		}
		list, err := d.Store.ListRuns(r.Context(), core.RunFilter{JobID: job, AgentID: agent, Status: st, Limit: limit + 1, Before: before})
		out := []runJSON{}
		for _, x := range cut(w, r, list, limit, func(x core.Run) core.Cursor { return core.Cursor{At: x.QueuedAt, ID: x.ID} }) {
			a := toRunJSON(x, d.CanCommands(r))
			a.Progress = d.Progress(r.Context(), x.ID)
			out = append(out, a)
		}
		return out, err
	}))
	mux.HandleFunc("GET /api/v1/runs/{id}", d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathInt(r, "id")
		if err != nil {
			return nil, err
		}
		x, err := d.Store.GetRun(r.Context(), id)
		if err != nil {
			return nil, err
		}
		a := toRunJSON(x, d.CanCommands(r))
		a.Progress = d.Progress(r.Context(), x.ID)
		return a, nil
	}))
	mux.HandleFunc("POST /api/v1/runs/{id}/cancel", d.Gate(core.PermRun, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := pathInt(r, "id")
		if err != nil {
			return nil, err
		}
		queued, conflict, err := d.CancelRun(r, id)
		if conflict {
			return nil, refused(http.StatusConflict, err)
		} else if err != nil {
			return nil, err
		}
		state := "stopping"
		if queued {
			state = "cancelled"
		}
		return map[string]any{"run_id": id, "state": state}, nil
	}))
	mux.HandleFunc("GET /api/v1/report", d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		rep, err := d.Report(r)
		if err != nil {
			return nil, refused(http.StatusBadRequest, err)
		}
		jobs := []map[string]any{}
		for _, j := range rep.Jobs {
			jobs = append(jobs, map[string]any{"job_id": j.JobID, "job": j.Name, "agent": j.Hostname, "runs": j.Runs,
				"success": j.Success, "warning": j.Warning, "failed": j.Failed, "success_rate": j.SuccessRate,
				"last_status": j.LastStatus, "last_good_backup": j.LastSuccess, "uploaded_bytes": j.BytesStored,
				"restore_test": j.LastTest, "restore_test_at": j.LastTestAt})
		}
		return map[string]any{"from": rep.From, "to": rep.To, "label": rep.Label, "scope": rep.Scope,
			"tag": rep.Tag, "note": rep.Note,
			"backups": rep.Backups, "success": rep.Success, "warning": rep.Warning, "failed": rep.Failed,
			"success_rate": rep.SuccessRate, "read_bytes": rep.BytesRead, "uploaded_bytes": rep.BytesStored,
			"restores": rep.Restores, "restore_tests": rep.Tests, "restore_tests_failed": rep.TestsFailed,
			"suspicious": rep.Suspicious, "jobs": jobs}, nil
	}))
	mux.HandleFunc("GET /api/v1/targets", d.Gate(core.PermView, func(w http.ResponseWriter, r *http.Request) (any, error) {
		list, err := d.Store.ListTargets(r.Context())
		out := []map[string]any{}
		for _, t := range list { // no credentials
			out = append(out, map[string]any{"id": t.ID, "name": t.Name, "kind": t.Kind, "location": t.URL,
				"encrypted": t.Encrypted, "immutable_days": t.S3LockDays, "agents_only": t.AgentsOnly, "uploads": t.UploadCount()})
		}
		return out, err
	}))
	registerMore(mux, d)
	registerRead(mux, d)
}
