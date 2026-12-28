// Package runstate holds the values and calculations of a run that are
// shared by the console, its REST view and the agent protocol. It has no
// persistence or transport dependency.
package runstate

import "time"

// Status is the state of a run. The string values are stored in the
// database and sent by the API, so they must not change.
type Status string

// Run statuses.
const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSuccess   = "success"
	StatusWarning   = "warning" // finished, but some files had errors
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
)

// Terminal reports whether a run with s is finished. Unknown values are
// not terminal: an older program must keep a newer run visible as pending
// rather than treat it as done.
func (s Status) Terminal() bool {
	switch s {
	case StatusSuccess, StatusWarning, StatusFailed, StatusCancelled:
		return true
	}
	return false
}

// ValidStatus reports whether s is a known run status.
func ValidStatus(s string) bool {
	switch Status(s) {
	case StatusQueued, StatusRunning, StatusSuccess, StatusWarning, StatusFailed, StatusCancelled:
		return true
	}
	return false
}

// Run kinds. The constants stay untyped so existing code that compares
// them with strings and API values keeps compiling unchanged.
const (
	KindBackup           = "backup"
	KindRestore          = "restore"
	KindImageBackup      = "image-backup"
	KindImageRestore     = "image-restore"
	KindImageFileRestore = "image-file-restore"
	KindCopy             = "copy"
	KindVerify           = "verify"
	KindVMBackup         = "vm-backup"
	KindVMRestore        = "vm-restore"
	KindSystemBackup     = "system-backup"
	KindSystemRestore    = "system-restore"
	KindVMFileRestore    = "vm-file-restore"
	KindVMInstant        = "vm-instant"
	KindVMInstantFinish  = "vm-instant-finish"
	KindVMInstantDiscard = "vm-instant-discard"
	KindVMReplica        = "vm-replica"
	KindSQLBackup        = "sql-backup"
	KindSQLLog           = "sql-log"
	KindSQLRestore       = "sql-restore"
	KindVMReplicaStart   = "vm-replica-start"
	KindAgentUpdate      = "agent-update"
	KindAgentUninstall   = "agent-uninstall"
	KindAgentLog         = "agent-log"
	KindRepoCheck        = "repo-check"
	KindRepoRepair       = "repo-repair"
	KindRepoScan         = "repo-scan"
	KindLeftoverCleanup  = "leftover-cleanup"
	KindVMwareProbe      = "vmware-probe"
	KindTargetTest       = "target-test"
	KindSnapshotDelete   = "snapshot-delete"
	KindRecover          = "recover"
	// KindM365Restore puts parts of a Microsoft 365 backup back into the
	// tenant, always into new places, after somebody signed in for it
	// (agents 0.80+).
	KindM365Restore = "m365-restore"
)

// Duration returns how long a run took, or has been running when finishedAt
// is nil. A run that has not started has duration zero.
func Duration(startedAt, finishedAt *time.Time, now time.Time) time.Duration {
	if startedAt == nil {
		return 0
	}
	end := now
	if finishedAt != nil {
		end = *finishedAt
	}
	return end.Sub(*startedAt).Round(time.Second)
}
