package core

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/max-zit/backupzit/internal/api"
)

type fakeBackend struct{ Reader }

func (fakeBackend) Summary(context.Context) (Summary, error)       { return Summary{}, nil }
func (fakeBackend) ListAgents(context.Context) ([]Agent, error)    { return nil, nil }
func (fakeBackend) GetAgent(context.Context, int64) (Agent, error) { return Agent{}, nil }
func (fakeBackend) ListJobs(context.Context) ([]Job, error)        { return nil, nil }
func (fakeBackend) GetJob(context.Context, int64) (Job, error)     { return Job{}, nil }
func (fakeBackend) ListRuns(context.Context, RunFilter) ([]Run, error) {
	return nil, nil
}
func (fakeBackend) GetRun(context.Context, int64) (Run, error) { return Run{}, nil }
func (fakeBackend) ListTargets(context.Context) ([]Target, error) {
	return nil, nil
}
func (fakeBackend) QueueBackup(context.Context, int64, string) (int64, error) {
	return 0, nil
}
func (fakeBackend) QueueBackupOnly(context.Context, int64, string) (int64, error) {
	return 0, nil
}
func (fakeBackend) QueueRestoreTest(context.Context, int64, string) (int64, error) {
	return 0, nil
}
func (fakeBackend) QueueRepoCheck(context.Context, int64, string) (int64, error) {
	return 0, nil
}
func (fakeBackend) QueueAgentLog(context.Context, int64) (int64, error) { return 0, nil }
func (fakeBackend) AgentLog(context.Context, int64) (string, error)     { return "", nil }
func (fakeBackend) SetJobEnabled(context.Context, int64, bool) error    { return nil }
func (fakeBackend) QueueRestore(context.Context, int64, int64, string, []string, bool) (int64, error) {
	return 0, nil
}

func TestNotFoundMapping(t *testing.T) {
	if err := NotFound(pgx.ErrNoRows); !errors.Is(err, ErrNotFound) {
		t.Errorf("pgx.ErrNoRows must map to ErrNotFound, got %v", err)
	}
	boom := errors.New("boom")
	if err := NotFound(boom); !errors.Is(err, boom) {
		t.Errorf("other errors must pass through, got %v", err)
	}
	if err := NotFound(nil); err != nil {
		t.Errorf("nil must stay nil, got %v", err)
	}
}

func TestNewStore(t *testing.T) {
	s := NewStore(fakeBackend{})
	if s == nil {
		t.Fatal("NewStore must return a Store")
	}
	if _, err := s.Summary(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if recover() == nil {
			t.Error("NewStore(nil) must panic")
		}
	}()
	_ = NewStore(nil)
}

func TestAgentNameAndMissing(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	seen := now.Add(-time.Hour)
	a := Agent{Hostname: "srv1", LastSeen: &seen}
	if a.Name() != "srv1" {
		t.Errorf("Name fallback = %q", a.Name())
	}
	a.DisplayName = "Customer"
	if a.Name() != "Customer" {
		t.Errorf("Name = %q", a.Name())
	}
	if !a.Missing(now) {
		t.Error("unseen for an hour with the default threshold must be missing")
	}
	if got := a.MissingThreshold(); got != 15*time.Minute {
		t.Errorf("default threshold = %v", got)
	}
	never := Agent{Hostname: "x", MissingAfter: -1, LastSeen: &seen}
	if never.Missing(now) || never.MissingThreshold() != 0 {
		t.Error("MissingAfter -1 must never count as missing")
	}
	rec := Agent{Hostname: "x", Recovery: true, LastSeen: &seen}
	if rec.Missing(now) {
		t.Error("recovery agents never count as missing")
	}
	if MissingAgents([]Agent{a, never, rec}, now) != 1 {
		t.Error("MissingAgents must count only a")
	}
}

func TestTargetUploadCount(t *testing.T) {
	cases := map[Target]int{
		{Kind: "s3", Uploads: 7}:    7,
		{Kind: "s3"}:                4,
		{Kind: "azure"}:             4,
		{Kind: "hardened"}:          4,
		{Kind: "local"}:             2,
		{Kind: "sftp", Uploads: 9}:  2,
		{Kind: "local", Uploads: 9}: 2,
		{Kind: "smb"}:               2,
	}
	for tgt, want := range cases {
		if got := tgt.UploadCount(); got != want {
			t.Errorf("%+v UploadCount = %d, want %d", tgt, got, want)
		}
	}
}

func TestRunWithoutCommandOutput(t *testing.T) {
	cmds, _ := json.Marshal([]api.CommandResult{{Stage: "before", Output: "secret"}})
	r := Run{Commands: cmds, Errors: []string{"command output: secret", "other"}}
	out := r.WithoutCommandOutput()
	if len(out.Errors) != 1 || out.Errors[0] != "other" {
		t.Errorf("errors = %v", out.Errors)
	}
	got := out.CommandResults()
	if len(got) != 1 || got[0].Output != "" || got[0].Stage != "before" {
		t.Errorf("commands = %+v", got)
	}
	if r.Errors[0] != "command output: secret" {
		t.Error("the original run must stay unchanged")
	}
}

func TestRPO(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	last := now.Add(-48 * time.Hour)
	j := Job{Enabled: true, CreatedAt: now.Add(-24 * time.Hour), RPOHours: 24}
	hours, missed, good := RPO(j, &JobCoverage{LastOK: &last}, now)
	if hours != 24 || !missed || good == nil || !good.Equal(last) {
		t.Errorf("RPO = %d, %v, %v", hours, missed, good)
	}
	j.Enabled = false
	if _, missed, _ := RPO(j, nil, now); missed {
		t.Error("a disabled job never misses its RPO")
	}
	if h, _, _ := RPO(Job{}, nil, now); h != 0 {
		t.Errorf("no RPO set: hours = %d", h)
	}
}

func TestRunStatuses(t *testing.T) {
	want := []string{api.StatusQueued, api.StatusRunning, api.StatusSuccess, api.StatusWarning, api.StatusFailed, api.StatusCancelled}
	if len(RunStatuses) != len(want) {
		t.Fatalf("RunStatuses = %v", RunStatuses)
	}
	for i := range want {
		if RunStatuses[i] != want[i] {
			t.Errorf("RunStatuses[%d] = %q, want %q", i, RunStatuses[i], want[i])
		}
	}
}
