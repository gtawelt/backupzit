package authz

// Role is a fixed set of permissions.
type Role struct {
	Key, Name, Description string
	Perms                  []Perm
}

// Roles is the fixed console role matrix. The authentication layer decides
// whether a user is active; this package only maps a role to its permissions.
var Roles = []Role{
	{"admin", "Administrator", "Full access, including users, settings, storage credentials and recovery keys.",
		[]Perm{PermView, PermRun, PermRestore, PermRestoreOther, PermJobs, PermAgents, PermStorage, PermSettings, PermUsers}},
	{"operator", "Backup operator", "Manages jobs and schedules, runs backups and restores, updates and removes agents. Cannot add agents or VMware proxies or create recovery codes (they receive storage credentials), see storage credentials or recovery keys, or change users and settings. The agent that runs a restore receives the credentials of its storage.",
		[]Perm{PermView, PermRun, PermRestore, PermJobs, PermAgents}},
	{"restore", "Restore operator", "Help desk: sees everything, restores files and disks and can start backups, but cannot change jobs.",
		[]Perm{PermView, PermRun, PermRestore}},
	{"viewer", "Viewer", "Read-only: dashboard, activity, calendar, reports and documentation.",
		[]Perm{PermView}},
}

// PermissionInfo describes a permission for the roles overview.
type PermissionInfo struct {
	Perm Perm
	Name string
}

// AllPerms lists the permissions for the roles overview.
var AllPerms = []PermissionInfo{
	{PermView, "View dashboards, activity, reports"}, {PermRun, "Start backups"}, {PermRestore, "Restore files and disks"},
	{PermRestoreOther, "Restore onto another computer than the one a backup is from"},
	{PermJobs, "Manage jobs and report schedules"}, {PermAgents, "Update and remove agents"},
	{PermStorage, "Storage targets, recovery keys, adding agents and VMware proxies, recovery codes"}, {PermSettings, "Settings and LDAP"}, {PermUsers, "Users and audit log"},
}

// RoleByKey returns the role with key.
func RoleByKey(k string) (Role, bool) {
	for _, r := range Roles {
		if r.Key == k {
			return r, true
		}
	}
	return Role{}, false
}

// Has reports whether the role grants p.
func (r Role) Has(p Perm) bool {
	for _, x := range r.Perms {
		if x == p {
			return true
		}
	}
	return false
}

// Allows reports whether role key grants p. Unknown roles grant nothing.
func Allows(role string, p Perm) bool {
	r, ok := RoleByKey(role)
	return ok && r.Has(p)
}
