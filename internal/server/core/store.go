package core

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/max-zit/backupzit/internal/api"
)

// ErrNotFound is returned when a row that must exist does not.
var ErrNotFound = errors.New("not found")

// ErrRunActive is returned when a job already has a queued or running run.
var ErrRunActive = errors.New("job already has a queued or running backup")

// NotFound maps pgx.ErrNoRows to ErrNotFound and passes every other
// error (including nil) through unchanged.
func NotFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Perm is a permission key a REST route requires; the values are the
// server's Perm strings (see internal/server/users.go). The gate that
// checks them stays in internal/server (token authentication, login
// guard,LDAP and 2FA handling); this package only names the keys.
type Perm string

// Permission keys for the REST routes.
const (
	PermView     Perm = "view"
	PermRun      Perm = "run"
	PermRestore  Perm = "restore"
	PermJobs     Perm = "jobs"
	PermAgents   Perm = "agents"
	PermSettings Perm = "settings"
)

// JobCopy is the kind of a copy job (a copy of another job's backups).
const JobCopy = "copy"

// RunStatuses are the statuses a run can have (REST API filter).
var RunStatuses = []string{api.StatusQueued, api.StatusRunning, api.StatusSuccess, api.StatusWarning, api.StatusFailed, api.StatusCancelled}

// Agent is the REST view of an agent (subset of the server's Agent with
// the fields the REST handlers read).
type Agent struct {
	ID           int64
	UUID         string
	Hostname     string
	RepoDir      string
	OS           string
	Arch         string
	Version      string
	EnrolledAt   time.Time
	LastSeen     *time.Time
	Recovery     bool
	MaxRuns      int
	LocalIPs     []string
	RemoteAddr   string
	DisplayName  string
	Tags         []string
	MissingAfter int
	OSFamily     string
	UserMode     bool
	RemovedAt    *time.Time
}

// Name is the name shown for the agent: the display name, else the host
// name.
func (a Agent) Name() string {
	if a.DisplayName != "" {
		return a.DisplayName
	}
	return a.Hostname
}

// Online reports whether the agent polled recently.
func (a Agent) Online() bool {
	return a.LastSeen != nil && time.Since(*a.LastSeen) < 3*time.Minute
}

const defaultMissingAfter = 15 * time.Minute

// MissingThreshold is how long the agent may go without contact before it
// counts as missing; 0 for never. Recovery agents never count.
func (a Agent) MissingThreshold() time.Duration {
	switch {
	case a.MissingAfter < 0 || a.Recovery:
		return 0
	case a.MissingAfter == 0:
		return defaultMissingAfter
	}
	return time.Duration(a.MissingAfter) * time.Minute
}

// AlwaysOn reports whether the agent counts as missing after the default
// 15 minutes (the REST status and metrics fields).
func (a Agent) AlwaysOn() bool { return a.MissingAfter == 0 && !a.Recovery }

// Missing reports whether the agent counts as missing at now.
func (a Agent) Missing(now time.Time) bool {
	d := a.MissingThreshold()
	if d == 0 {
		return false
	}
	return a.LastSeen == nil || now.Sub(*a.LastSeen) > d
}

// MissingAgents counts the agents missing at now.
func MissingAgents(agents []Agent, now time.Time) int {
	n := 0
	for _, a := range agents {
		if a.Missing(now) {
			n++
		}
	}
	return n
}

// Job is the REST view of a job. RPOHours is copied out of the server's
// job options; the rest of the options stay server-side.
type Job struct {
	ID             int64
	Kind           string
	AgentID        int64
	Hostname       string
	TargetID       int64
	TargetName     string
	Name           string
	Paths          []string
	Excludes       []string
	Schedule       string
	Enabled        bool
	LastSched      *time.Time
	SourceJobID    *int64
	SourceJobName  *string
	RetentionHold  bool
	VMwareHostID   *int64
	VMwareHostName *string
	GroupID        *int64
	GroupName      *string
	CreatedAt      time.Time
	LastStatus     *string
	LastFinished   *time.Time
	RPOHours       int
}

// LastTest is the newest finished restore test of a job (REST API).
type LastTest struct {
	RunID      int64      `json:"run_id"`
	Status     string     `json:"status"`
	FinishedAt *time.Time `json:"finished_at"`
	Detail     string     `json:"detail"`
}

// RunCategory groups run kinds for API clients: "backup", "restore_test",
// "check", "restore" or "other".
func RunCategory(kind string) string {
	switch kind {
	case api.KindBackup, api.KindImageBackup, api.KindVMBackup, api.KindSystemBackup, api.KindSQLBackup, api.KindSQLLog, api.KindCopy:
		return "backup"
	case api.KindVerify:
		return "restore_test"
	case api.KindRepoCheck:
		return "check"
	case api.KindRestore, api.KindImageRestore, api.KindImageFileRestore, api.KindVMRestore, api.KindVMFileRestore, api.KindSystemRestore, api.KindSQLRestore:
		return "restore"
	}
	return "other"
}

// Run is the REST view of a run.
type Run struct {
	ID         int64
	AgentID    int64
	Hostname   string
	JobID      *int64
	JobName    *string
	Kind       string
	Status     string
	Trigger    string
	SnapshotID string
	Expired    bool
	Anomaly    string
	QueuedAt   time.Time
	StartedAt  *time.Time
	FinishedAt *time.Time
	Stats      json.RawMessage
	Errors     []string
	Message    string
	Commands   json.RawMessage
}

// Duration returns how long the run took (or has been running).
func (r Run) Duration() time.Duration {
	if r.StartedAt == nil {
		return 0
	}
	end := time.Now()
	if r.FinishedAt != nil {
		end = *r.FinishedAt
	}
	return end.Sub(*r.StartedAt).Round(time.Second)
}

// CommandResults decodes the commands before and after the backup.
func (r Run) CommandResults() []api.CommandResult {
	var c []api.CommandResult
	if len(r.Commands) > 0 {
		_ = json.Unmarshal(r.Commands, &c)
	}
	return c
}

const commandOutputPrefix = "command output: "

// WithoutCommandOutput is the run as users see it who may not see the
// commands: the output is left out, also from the errors.
func (r Run) WithoutCommandOutput() Run {
	if c := r.CommandResults(); len(c) > 0 {
		for i := range c {
			c[i].Output = ""
		}
		r.Commands, _ = json.Marshal(c)
	}
	if slices.ContainsFunc(r.Errors, func(e string) bool { return strings.HasPrefix(e, commandOutputPrefix) }) {
		errs := make([]string, 0, len(r.Errors))
		for _, e := range r.Errors {
			if !strings.HasPrefix(e, commandOutputPrefix) {
				errs = append(errs, e)
			}
		}
		r.Errors = errs
	}
	return r
}

// Target is the REST view of a storage target (no credentials).
type Target struct {
	ID         int64
	Name       string
	Kind       string
	URL        string
	S3LockDays int
	Uploads    int
	Encrypted  bool
	AgentsOnly bool
	CreatedAt  time.Time
}

// UploadCount is the upload count the target uses: its own on S3 and
// Azure, 4 on a hardened repository and 2 elsewhere.
func (t Target) UploadCount() int {
	switch {
	case (t.Kind == "s3" || t.Kind == "azure") && t.Uploads > 0:
		return t.Uploads
	case t.Kind == "s3" || t.Kind == "azure" || t.Kind == "hardened":
		return 4
	}
	return 2
}

// Summary holds the dashboard counters the REST status reads.
type Summary struct {
	Agents, AgentsOnline, Jobs, Targets     int
	Runs24h, Failed24h, Warning24h, Running int
	Suspicious                              int
}

// JobCoverage summarises what a job protects, from its newest successful
// backup.
type JobCoverage struct {
	Unit   string
	Items  []string
	LastOK *time.Time
	Points int
	Size   uint64
}

// RPO is a job's standing against its RPO in hours: the newest good
// backup (or, without one, the job itself) older than the RPO misses it.
// A disabled job never misses.
func RPO(j Job, c *JobCoverage, now time.Time) (hours int, missed bool, lastGood *time.Time) {
	hours = j.RPOHours
	if c != nil {
		lastGood = c.LastOK
	}
	if hours <= 0 || !j.Enabled {
		return hours, false, lastGood
	}
	limit := time.Duration(hours) * time.Hour
	if lastGood == nil {
		return hours, now.Sub(j.CreatedAt) > limit, lastGood
	}
	return hours, now.Sub(*lastGood) > limit, lastGood
}

// TargetUsage is the space a storage target's repositories take.
type TargetUsage struct {
	Used         uint64
	Repos        int
	Total, Free  uint64
	GrowthPerDay float64
	Trend        bool
	FullInDays   int
}

// UsedPercent is the share of the capacity in use.
func (u *TargetUsage) UsedPercent() int {
	if u.Total == 0 {
		return 0
	}
	return int(math.Round(float64(u.Total-u.Free) * 100 / float64(u.Total)))
}

// RunFilter narrows ListRuns.
type RunFilter struct {
	JobID   int64
	AgentID int64
	Status  string
	Limit   int
}

// Report is the REST view of a report for a period.
type Report struct {
	From, To                          time.Time
	Label, Scope                      string
	Backups, Success, Warning, Failed int
	Restores, Tests, TestsFailed      int
	Suspicious                        int
	SuccessRate                       float64
	BytesRead, BytesStored            uint64
	Jobs                              []JobReport
}

// JobReport is one job's line in a Report.
type JobReport struct {
	JobID       *int64
	Name        string
	Hostname    string
	Runs        int
	Success     int
	Warning     int
	Failed      int
	SuccessRate float64
	LastStatus  string
	LastSuccess *time.Time
	BytesStored uint64
	LastTest    string
	LastTestAt  *time.Time
}

// VMwareHost is the web handlers' view of an ESXi host or vCenter (plan
// 05-08): the fields the handlers read and write; inventory decoding
// stays server-side.
type VMwareHost struct {
	ID           int64
	Name         string
	Address      string
	Username     string
	Password     string
	Thumbprint   string
	SSHHostKey   string
	Method       string
	ProxyAgentID *int64
	HotAdd       bool
	ViaProxy     bool
	RepoDir      string
	Inventory    json.RawMessage
	Version      string
	APIWrites    bool
	SSHOK        bool
	LastError    string
}

var certChangedRe = regexp.MustCompile(`certificate changed \((SHA256:[A-Za-z0-9+/=]{43,44}), expected`)

// NewCertificate is the fingerprint of a changed certificate the host
// presented at the last check ("" if the pinned one still matches).
func (h VMwareHost) NewCertificate() string {
	if m := certChangedRe.FindStringSubmatch(h.LastError); m != nil {
		return m[1]
	}
	return ""
}

// Backend is what the service core needs from the server: the existing
// server Store implements it through an adapter in internal/server.
// Handler packages never see the server types behind it.
type Backend interface {
	Summary(ctx context.Context) (Summary, error)
	ListAgents(ctx context.Context) ([]Agent, error)
	GetAgent(ctx context.Context, id int64) (Agent, error)
	ListJobs(ctx context.Context) ([]Job, error)
	GetJob(ctx context.Context, id int64) (Job, error)
	ListRuns(ctx context.Context, f RunFilter) ([]Run, error)
	GetRun(ctx context.Context, id int64) (Run, error)
	ListTargets(ctx context.Context) ([]Target, error)
	QueueBackup(ctx context.Context, jobID int64, trigger string) (int64, error)
	QueueBackupOnly(ctx context.Context, jobID int64, trigger string) (int64, error)
	QueueRestoreTest(ctx context.Context, jobID int64, trigger string) (int64, error)
	QueueRepoCheck(ctx context.Context, jobID int64, trigger string) (int64, error)
	QueueAgentLog(ctx context.Context, agentID int64) (int64, error)
	AgentLog(ctx context.Context, runID int64) (string, error)
	SetJobEnabled(ctx context.Context, id int64, enabled bool) error
	QueueRestore(ctx context.Context, backupRunID, agentID int64, target string, includes []string, verify bool) (int64, error)
}

// Store is the service-core handle the REST handlers work against. It
// delegates to the Backend; NewStore is the only constructor.
type Store struct {
	backend Backend
}

// NewStore returns the Store over backend. It panics on a nil backend:
// a handler without a core must fail at wiring time, not per request.
func NewStore(backend Backend) *Store {
	if backend == nil {
		panic("core: NewStore with a nil backend")
	}
	return &Store{backend: backend}
}

// Summary returns the dashboard counters.
func (s *Store) Summary(ctx context.Context) (Summary, error) { return s.backend.Summary(ctx) }

// ListAgents returns every agent.
func (s *Store) ListAgents(ctx context.Context) ([]Agent, error) { return s.backend.ListAgents(ctx) }

// GetAgent returns one agent.
func (s *Store) GetAgent(ctx context.Context, id int64) (Agent, error) {
	return s.backend.GetAgent(ctx, id)
}

// ListJobs returns every job.
func (s *Store) ListJobs(ctx context.Context) ([]Job, error) { return s.backend.ListJobs(ctx) }

// GetJob returns one job.
func (s *Store) GetJob(ctx context.Context, id int64) (Job, error) { return s.backend.GetJob(ctx, id) }

// ListRuns returns the runs matching the filter.
func (s *Store) ListRuns(ctx context.Context, f RunFilter) ([]Run, error) {
	return s.backend.ListRuns(ctx, f)
}

// GetRun returns one run.
func (s *Store) GetRun(ctx context.Context, id int64) (Run, error) { return s.backend.GetRun(ctx, id) }

// ListTargets returns every storage target.
func (s *Store) ListTargets(ctx context.Context) ([]Target, error) {
	return s.backend.ListTargets(ctx)
}

// QueueBackup queues a backup run, chained jobs included.
func (s *Store) QueueBackup(ctx context.Context, jobID int64, trigger string) (int64, error) {
	return s.backend.QueueBackup(ctx, jobID, trigger)
}

// QueueBackupOnly queues a backup run without the chained jobs.
func (s *Store) QueueBackupOnly(ctx context.Context, jobID int64, trigger string) (int64, error) {
	return s.backend.QueueBackupOnly(ctx, jobID, trigger)
}

// QueueRestoreTest queues a restore test for a job.
func (s *Store) QueueRestoreTest(ctx context.Context, jobID int64, trigger string) (int64, error) {
	return s.backend.QueueRestoreTest(ctx, jobID, trigger)
}

// QueueRepoCheck queues a data check of a job's storage.
func (s *Store) QueueRepoCheck(ctx context.Context, jobID int64, trigger string) (int64, error) {
	return s.backend.QueueRepoCheck(ctx, jobID, trigger)
}

// QueueAgentLog queues an agent-log upload.
func (s *Store) QueueAgentLog(ctx context.Context, agentID int64) (int64, error) {
	return s.backend.QueueAgentLog(ctx, agentID)
}

// AgentLog returns the log an agent uploaded for a run.
func (s *Store) AgentLog(ctx context.Context, runID int64) (string, error) {
	return s.backend.AgentLog(ctx, runID)
}

// SetJobEnabled enables or disables a job.
func (s *Store) SetJobEnabled(ctx context.Context, id int64, enabled bool) error {
	return s.backend.SetJobEnabled(ctx, id, enabled)
}

// QueueRestore queues a restore of a backup run.
func (s *Store) QueueRestore(ctx context.Context, backupRunID, agentID int64, target string, includes []string, verify bool) (int64, error) {
	return s.backend.QueueRestore(ctx, backupRunID, agentID, target, includes, verify)
}
