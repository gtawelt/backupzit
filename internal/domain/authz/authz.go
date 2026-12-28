// Package authz names the permissions a console role can grant. The role
// matrix and the authentication itself remain in the console.
package authz

// Perm is something a role allows.
type Perm string

const (
	PermView    Perm = "view"    // dashboards, activity, calendar, reports, docs
	PermRun     Perm = "run"     // start a backup of an existing job
	PermRestore Perm = "restore" // restore files and disk images onto the computer they are from
	PermJobs    Perm = "jobs"    // create, change, delete jobs; report schedules
	PermAgents  Perm = "agents"  // update and remove agents
	// PermRestoreOther restores onto another computer than the one a backup
	// is from. A setting of the console can extend it to further roles that
	// may restore (audit 12/2026, N-3).
	PermRestoreOther Perm = "restore-other"
	// PermStorage also adds agents, chooses VMware proxies and creates
	// recovery codes: an agent gets the storage credentials and recovery key
	// of its jobs (H-N2, U2).
	PermStorage  Perm = "storage"  // storage targets, credentials, recovery keys
	PermSettings Perm = "settings" // email, sessions, LDAP
	PermUsers    Perm = "users"    // users and the audit log
)
