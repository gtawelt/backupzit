package core

import (
	"context"
	"time"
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

// Reader is the part of Backend behind these pages.
type Reader interface {
	RestorePoints(ctx context.Context, f RestorePointFilter) ([]RestorePoint, error)
	Audit(ctx context.Context, f AuditFilter) ([]AuditEntry, error)
	OpenApprovals(ctx context.Context) ([]Approval, error)
	Calendar(ctx context.Context, from, until time.Time, agentID int64) ([]CalendarEntry, error)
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
