package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/max-zit/backupzit/internal/server/core"
	"github.com/max-zit/backupzit/internal/server/restapi"
)

// REST wiring (plan 05-07): the handlers live in internal/server/restapi
// and work against the service core (internal/server/core). This adapter
// backs the core with the existing server Store — sole SQL source, no
// behaviour change — and supplies the server-side services the handlers
// must not import (gate, audit, coverage, progress, report, metrics).

// coreBackend adapts *Store to core.Backend by converting the DTOs.
type coreBackend struct{ s *Server }

func coreAgent(a Agent) core.Agent {
	return core.Agent{
		ID: a.ID, UUID: a.UUID, Hostname: a.Hostname, RepoDir: a.RepoDir,
		OS: a.OS, Arch: a.Arch, Version: a.Version, EnrolledAt: a.EnrolledAt,
		LastSeen: a.LastSeen, Recovery: a.Recovery, MaxRuns: a.MaxRuns,
		LocalIPs: a.LocalIPs, RemoteAddr: a.RemoteAddr,
		DisplayName: a.DisplayName, Tags: a.Tags,
		MissingAfter: a.MissingAfter, OSFamily: a.OSFamily, UserMode: a.UserMode, RemovedAt: a.RemovedAt,
	}
}

func coreJob(j Job) core.Job {
	return core.Job{
		ID: j.ID, Kind: j.Kind, AgentID: j.AgentID, Hostname: j.Hostname,
		TargetID: j.TargetID, TargetName: j.TargetName, Name: j.Name,
		Paths: j.Paths, Excludes: j.Excludes, Schedule: j.Schedule,
		Enabled: j.Enabled, LastSched: j.LastSched,
		SourceJobID: j.SourceJobID, SourceJobName: j.SourceJobName,
		RetentionHold: j.RetentionHold, VMwareHostID: j.VMwareHostID,
		VMwareHostName: j.VMwareHostName, GroupID: j.GroupID, GroupName: j.GroupName,
		CreatedAt: j.CreatedAt, LastStatus: j.LastStatus, LastFinished: j.LastFinished,
		RPOHours: j.Options.RPOHours,
	}
}

func coreRun(r Run) core.Run {
	return core.Run{
		ID: r.ID, AgentID: r.AgentID, Hostname: r.Hostname,
		JobID: r.JobID, JobName: r.JobName, Kind: r.Kind, Status: r.Status,
		Trigger: r.Trigger, SnapshotID: r.SnapshotID, Expired: r.Expired,
		Anomaly: r.Anomaly, QueuedAt: r.QueuedAt, StartedAt: r.StartedAt,
		FinishedAt: r.FinishedAt, Stats: r.Stats, Errors: r.Errors,
		Message: r.Message, Commands: r.Commands, RestoredTo: r.RestoredTo(),
	}
}

func coreTarget(t Target) core.Target {
	return core.Target{
		ID: t.ID, Name: t.Name, Kind: t.Kind, URL: t.URL,
		S3LockDays: t.S3LockDays, Uploads: t.Uploads, Encrypted: t.Encrypted,
		AgentsOnly: t.AgentsOnly, WarnBytes: t.WarnBytes, CreatedAt: t.CreatedAt,
	}
}

func (b coreBackend) Summary(ctx context.Context) (core.Summary, error) {
	x, err := b.s.store.Summary(ctx)
	return core.Summary{
		Agents: x.Agents, AgentsOnline: x.AgentsOnline, Jobs: x.Jobs, Targets: x.Targets,
		Runs24h: x.Runs24h, Failed24h: x.Failed24h, Warning24h: x.Warning24h,
		Running: x.Running, Suspicious: x.Suspicious,
	}, err
}

func (b coreBackend) ListAgents(ctx context.Context) ([]core.Agent, error) {
	list, err := b.s.store.ListAgents(ctx)
	out := make([]core.Agent, len(list))
	for i, a := range list {
		out[i] = coreAgent(a)
	}
	return out, err
}

func (b coreBackend) GetAgent(ctx context.Context, id int64) (core.Agent, error) {
	a, err := b.s.store.GetAgent(ctx, id)
	return coreAgent(a), err
}

func (b coreBackend) ListJobs(ctx context.Context) ([]core.Job, error) {
	list, err := b.s.store.ListJobs(ctx)
	out := make([]core.Job, len(list))
	for i, j := range list {
		out[i] = coreJob(j)
	}
	return out, err
}

func (b coreBackend) GetJob(ctx context.Context, id int64) (core.Job, error) {
	j, err := b.s.store.GetJob(ctx, id)
	return coreJob(j), err
}

func (b coreBackend) ListRuns(ctx context.Context, f core.RunFilter) ([]core.Run, error) {
	list, err := b.s.store.ListRuns(ctx, RunFilter{JobID: f.JobID, AgentID: f.AgentID, Status: f.Status, Limit: f.Limit, Before: f.Before})
	out := make([]core.Run, len(list))
	for i, r := range list {
		out[i] = coreRun(r)
	}
	return out, err
}

func (b coreBackend) RestorePoints(ctx context.Context, f core.RestorePointFilter) ([]core.RestorePoint, error) {
	list, err := b.s.store.restorePoints(ctx, f, 0)
	out := make([]core.RestorePoint, len(list))
	for i, p := range list {
		out[i] = core.RestorePoint{Run: coreRun(p.Run), TargetID: p.Run.TargetID, Target: p.Target, Size: p.Size, Copy: p.Copy}
	}
	return out, err
}

func (b coreBackend) Audit(ctx context.Context, f core.AuditFilter) ([]core.AuditEntry, error) {
	list, err := b.s.store.ListAuditFiltered(ctx, auditFilter{User: f.User, Action: f.Action, Since: f.Since, Until: f.Until, Limit: f.Limit, Before: f.Before})
	out := make([]core.AuditEntry, len(list))
	for i, a := range list {
		out[i] = core.AuditEntry{ID: a.ID, At: a.At, Username: a.Username, Action: a.Action, Detail: a.Detail, Remote: a.Remote}
	}
	return out, err
}

func (b coreBackend) OpenApprovals(ctx context.Context) ([]core.Approval, error) {
	list, _, err := b.s.store.ListApprovals(ctx)
	out := make([]core.Approval, len(list))
	for i, a := range list {
		out[i] = core.Approval{ID: a.ID, Action: a.Action, Title: a.Title(), ObjectID: a.ObjectID, ObjectName: a.ObjectName,
			RequestedBy: a.RequestedBy, RequestedAt: a.RequestedAt, ExpiresAt: a.Expires()}
	}
	return out, err
}

func (b coreBackend) RecoveryReadiness(ctx context.Context) ([]core.Readiness, error) {
	return b.s.recoveryReadiness(ctx, time.Now())
}

func (b coreBackend) Calendar(ctx context.Context, from, until time.Time, agentID int64) ([]core.CalendarEntry, error) {
	jobs, err := b.s.store.ListJobs(ctx)
	if err != nil {
		return nil, err
	}
	list, err := b.s.calendarEntries(ctx, jobs, from, until, time.Now(), agentID)
	out := make([]core.CalendarEntry, len(list))
	for i, e := range list {
		out[i] = core.CalendarEntry{Day: midnight(e.First), JobID: e.JobID, Job: e.JobName, Hostname: e.Hostname, JobKind: e.JobKind,
			First: e.First, Last: e.Last, Count: e.Count, Planned: e.ToCome, Status: e.Status}
	}
	return out, err
}

func (b coreBackend) GetRun(ctx context.Context, id int64) (core.Run, error) {
	r, err := b.s.store.GetRun(ctx, id)
	return coreRun(r), err
}

func (b coreBackend) ListTargets(ctx context.Context) ([]core.Target, error) {
	list, err := b.s.store.ListTargets(ctx)
	out := make([]core.Target, len(list))
	for i, t := range list {
		out[i] = coreTarget(t)
	}
	return out, err
}

func (b coreBackend) QueueBackup(ctx context.Context, jobID int64, trigger string) (int64, error) {
	return b.s.store.QueueBackup(ctx, jobID, trigger)
}

func (b coreBackend) QueueBackupOnly(ctx context.Context, jobID int64, trigger string) (int64, error) {
	return b.s.store.QueueBackupOnly(ctx, jobID, trigger)
}

func (b coreBackend) QueueRestoreTest(ctx context.Context, jobID int64, trigger string) (int64, error) {
	return b.s.store.QueueRestoreTest(ctx, jobID, trigger)
}

func (b coreBackend) QueueRepoCheck(ctx context.Context, jobID int64, trigger string) (int64, error) {
	return b.s.store.QueueRepoCheck(ctx, jobID, trigger)
}

func (b coreBackend) QueueAgentLog(ctx context.Context, agentID int64) (int64, error) {
	return b.s.store.QueueAgentLog(ctx, agentID)
}

func (b coreBackend) AgentLog(ctx context.Context, runID int64) (string, error) {
	return b.s.store.AgentLog(ctx, runID)
}

func (b coreBackend) SetJobEnabled(ctx context.Context, id int64, enabled bool) error {
	return b.s.store.SetJobEnabled(ctx, id, enabled)
}

func (b coreBackend) QueueRestore(ctx context.Context, backupRunID, agentID int64, target string, includes []string, verify bool) (int64, error) {
	return b.s.store.QueueRestore(ctx, backupRunID, agentID, target, includes, verify)
}

// restapiDeps wires the REST handlers: the core over this server's store
// and the server-side services as callbacks. The gate is the unchanged
// s.api(Perm...) wrapper; a restapi.Error from a handler becomes the
// server's apiError with the same status and message.
func (s *Server) restapiDeps() restapi.Deps {
	return restapi.Deps{
		Store: core.NewStore(coreBackend{s: s}),
		Gate: func(perm core.Perm, h restapi.Handler) http.HandlerFunc {
			return s.api(Perm(perm), func(w http.ResponseWriter, r *http.Request) (any, error) {
				v, err := h(w, r)
				if err != nil {
					var re restapi.Error
					if errors.As(err, &re) {
						return nil, apiError{code: re.Code, msg: re.Msg, cause: re.Cause}
					}
					return nil, err
				}
				return v, nil
			})
		},
		Audit:     s.audit,
		Clock:     s.clock,
		Version:   s.Version,
		SourceURL: SourceURLFor,
		Coverage: func(ctx context.Context) map[int64]*core.JobCoverage {
			m := s.coverageMap(ctx)
			out := make(map[int64]*core.JobCoverage, len(m))
			for id, c := range m {
				if c == nil {
					continue
				}
				out[id] = &core.JobCoverage{Unit: c.Unit, Items: c.Items, LastOK: c.LastOK, Points: c.Points, Size: c.Size}
			}
			return out
		},
		Progress: func(ctx context.Context, runID int64) *restapi.Progress {
			run, err := s.store.GetRun(ctx, runID)
			if err != nil {
				return nil
			}
			p := s.apiProgressOf(ctx, run)
			if p == nil {
				return nil
			}
			return &restapi.Progress{
				Stage: p.Stage, Unit: p.Unit, Done: p.Done, Total: p.Total, Percent: p.Percent,
				Estimated: p.Estimated, Count: p.Count, CountUnit: p.CountUnit, SpeedPerS: p.SpeedPerS,
				SecondsLeft: p.SecondsLeft, Step: p.Step, StepDone: p.StepDone, StepTotal: p.StepTotal,
				VM: p.VM, VMsDone: p.VMsDone, VMsTotal: p.VMsTotal, StalledMinutes: p.StalledMinutes,
				ReportedAt: p.ReportedAt,
			}
		},
		LastTests: func(ctx context.Context) (map[int64]*core.LastTest, error) {
			return s.store.lastRestoreTests(ctx, 0)
		},
		CanCommands: canCommands,
		CancelRun: func(r *http.Request, id int64) (bool, bool, error) {
			queued, err := s.cancelRun(r, id)
			return queued, errors.Is(err, errNotCancellable) || errors.Is(err, errUpdateNotCancellable), err
		},
		Report: func(r *http.Request) (*core.Report, error) {
			rep, err := s.reportFromRequest(r)
			if err != nil {
				return nil, err
			}
			out := &core.Report{
				From: rep.Period.From, To: rep.Period.To, Label: rep.Period.Label, Scope: rep.Scope(),
				Backups: rep.Backups, Success: rep.Success, Warning: rep.Warning, Failed: rep.Failed,
				Restores: rep.Restores, Tests: rep.Tests, TestsFailed: rep.TestsFailed,
				Suspicious: rep.Suspicious, SuccessRate: rep.SuccessRate,
				BytesRead: rep.BytesRead, BytesStored: rep.BytesStored,
				Tag: rep.Tag, Note: rep.NoteIn(languages[0]),
			}
			for _, j := range rep.Jobs {
				out.Jobs = append(out.Jobs, core.JobReport{
					JobID: j.JobID, Name: j.Name, Hostname: j.Hostname, Runs: j.Runs,
					Success: j.Success, Warning: j.Warning, Failed: j.Failed, SuccessRate: j.SuccessRate,
					LastStatus: j.LastStatus, LastSuccess: j.LastSuccess, BytesStored: j.BytesStored,
					LastTest: j.LastTest, LastTestAt: j.LastTestAt,
				})
			}
			return out, nil
		},
		FourEyes: func(ctx context.Context) bool { return s.store.fourEyes(ctx) },
		StorageUsage: func(ctx context.Context, now time.Time) (map[int64]*core.TargetUsage, error) {
			m, err := s.store.storageUsage(ctx, now)
			out := make(map[int64]*core.TargetUsage, len(m))
			for id, u := range m {
				if u == nil {
					continue
				}
				out[id] = &core.TargetUsage{
					Used: u.Used, Repos: u.Repos, Total: u.Total, Free: u.Free,
					GrowthPerDay: u.GrowthPerDay, Trend: u.Trend, FullInDays: u.FullInDays,
				}
			}
			return out, err
		},
		MetricsText: s.metricsText,
		OpenAPI:     s.handleOpenAPI,
		RestoreAgent: func(ctx context.Context, runID int64) int64 {
			run, err := s.store.GetRun(ctx, runID)
			if err != nil {
				return 0
			}
			return s.store.restoreAgent(ctx, run)
		},
		SignInRestore: func(ctx context.Context, runID int64) (bool, error) {
			run, err := s.store.GetRun(ctx, runID)
			return err == nil && s.store.isM365Run(ctx, run), err
		},
		CheckDestination: s.checkRestoreDestination,
		CheckConsole: func(r *http.Request, runID int64, paths []string) error {
			run, err := s.store.GetRun(r.Context(), runID)
			if err != nil {
				return err
			}
			return s.checkConsoleConfigRestore(r, run, paths)
		},
		Describe:      DescribeSchedule,
		NextScheduled: NextRun,
	}
}
