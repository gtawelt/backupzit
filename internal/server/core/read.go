package core

import (
	"context"
	"time"

	"github.com/max-zit/backupzit/internal/domain/readiness"
)

// What a console page and the REST API both only read: restore points, the
// audit log, open approvals and the calendar. The server answers both from
// the same functions; the REST handlers reach them through Reader.

// Cursor is a place in a list ordered by time, newest first; ID decides
// between entries of the same time. New entries do not move it.
type Cursor struct {
	At time.Time
	ID int64
}

// RestorePoint is a backup that still exists and can be restored from.
type RestorePoint struct {
	Run Run
	// Target is the storage that holds it (TargetID nil: it was removed).
	TargetID *int64
	Target   string
	Size     uint64
	Copy     bool
}

// RestorePointFilter narrows RestorePoints.
type RestorePointFilter struct {
	JobID, AgentID int64
	Limit          int // 0: all
	Before         *Cursor
}

// AuditEntry is one line of the audit log.
type AuditEntry struct {
	ID                               int64
	At                               time.Time
	Username, Action, Detail, Remote string
}

// AuditFilter narrows Audit. Until is exclusive.
type AuditFilter struct {
	User, Action string
	Since, Until time.Time
	Limit        int
	Before       *Cursor
}

// Approval is a change that waits for a second user. What it changes to is
// left out: it can hold settings of accounts and storage.
type Approval struct {
	ID          int64
	Action      string
	Title       string
	ObjectID    int64
	ObjectName  string
	RequestedBy string
	RequestedAt time.Time
	ExpiresAt   time.Time
}

// CalendarEntry is one job on one day: the runs that started and those its
// schedule will still start.
type CalendarEntry struct {
	Day      time.Time
	JobID    int64
	Job      string
	Hostname string
	JobKind  string
	First    time.Time
	Last     time.Time
	// Count is all runs of the day, Planned those still to come.
	Count, Planned int
	// Status is the worst status of the runs that started ("" for none).
	Status string
}

// Readiness is the standing of a computer: can it be restored with the
// recovery media when the console is gone? Access tells what is held
// outside the console, never the credentials or a fingerprint of them.
type Readiness struct {
	AgentID int64
	Agent   string
	System  string // windows, linux, macos or ""
	State   readiness.State
	Reasons []readiness.Reason
	Access  readiness.Access
	// Backup is what the standing rests on, nil without a usable one.
	Backup *ReadinessBackup
	// TestedAt is the newest successful restore test of its job, TestRunID
	// the newest one of any result (0 for none).
	TestedAt  *time.Time
	TestRunID int64
}

// ReadinessBackup is the backup a computer would be restored from.
type ReadinessBackup struct {
	RunID    int64
	Kind     string
	At       time.Time
	JobID    *int64
	TargetID int64
	Target   string
}

// Reader is the part of Backend behind these pages.
type Reader interface {
	RestorePoints(ctx context.Context, f RestorePointFilter) ([]RestorePoint, error)
	Audit(ctx context.Context, f AuditFilter) ([]AuditEntry, error)
	OpenApprovals(ctx context.Context) ([]Approval, error)
	Calendar(ctx context.Context, from, until time.Time, agentID int64) ([]CalendarEntry, error)
	RecoveryReadiness(ctx context.Context) ([]Readiness, error)
}

// RestorePoints returns the backups that can be restored from, newest first.
func (s *Store) RestorePoints(ctx context.Context, f RestorePointFilter) ([]RestorePoint, error) {
	return s.backend.RestorePoints(ctx, f)
}

// Audit returns the audit log, newest first.
func (s *Store) Audit(ctx context.Context, f AuditFilter) ([]AuditEntry, error) {
	return s.backend.Audit(ctx, f)
}

// OpenApprovals returns the changes waiting for a second user, oldest first.
func (s *Store) OpenApprovals(ctx context.Context) ([]Approval, error) {
	return s.backend.OpenApprovals(ctx)
}

// Calendar returns the jobs of each day from from up to, not including, until.
func (s *Store) Calendar(ctx context.Context, from, until time.Time, agentID int64) ([]CalendarEntry, error) {
	return s.backend.Calendar(ctx, from, until, agentID)
}

// RecoveryReadiness returns the standing of every computer.
func (s *Store) RecoveryReadiness(ctx context.Context) ([]Readiness, error) {
	return s.backend.RecoveryReadiness(ctx)
}
