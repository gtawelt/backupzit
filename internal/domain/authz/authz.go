// Package authz names the permissions a console role can grant. The role
// matrix and the authentication itself remain in the console.
package authz

// Perm is something a role allows.
type Perm string

const (
	PermView    Perm = "view"    // dashboards, activity, calendar, reports, docs
	PermRun     Perm = "run"     // start a backup of an existing job
	PermRestore Perm = "restore" // restore files and disk images
	PermJobs    Perm = "jobs"    // create, change, delete jobs; report schedules
	PermAgents  Perm = "agents"  // update and remove agents
	// PermStorage also adds agents, chooses VMware proxies and creates
	// recovery codes: an agent gets the storage credentials and recovery key
	// of its jobs (H-N2, U2).
	PermStorage  Perm = "storage"  // storage targets, credentials, recovery keys
	PermSettings Perm = "settings" // email, sessions, LDAP
	PermUsers    Perm = "users"    // users and the audit log
)
