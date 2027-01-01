// Package approvals holds the pure four-eyes approval policy logic
// extracted from internal/server: unpacking a request's retention
// policy, its expiry, the backup-deleting classification, the action
// titles/permissions, the change key that tells pending requests apart
// and the fail-closed reading of the four-eyes setting. The Approval
// type itself stays in internal/server (its payload views JobChange
// and GroupUpdate and the page templates hang on it there), as do
// recording and deciding requests (database, mail, execution); the
// server keeps thin wrappers with the old method names so existing
// callers and templates keep working.
//
// Four-eyes approval (optional, off by default): with it on, deleting
// jobs, agents, ESXi hosts, storage targets and users, adding a
// storage target or a VMware host (and what hands out its password: another
// proxy, certificate or SSH host key), shortening a job's retention, resuming retention after a suspicious backup and
// turning the approval off again only take effect when a second user
// approves them. A single stolen or misused account then cannot remove
// the backups' configuration or let retention delete them.
package approvals

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/repo"
)

// TTL is how long a request waits for a decision (approvalTTL in the
// former server-internal code).
const TTL = 7 * 24 * time.Hour

// ActionInfo describes a change that needs approval.
type ActionInfo struct {
	Title string // English, translated in the console
	Perm  string // the approver needs it too (a server.Perm value)
}

// Actions is the former server-internal approvalActions map, verbatim.
var Actions = map[string]ActionInfo{
	"job.delete":              {"Delete backup job", "jobs"},
	"job.retention":           {"Shorten retention", "jobs"},
	"job.update":              {"Change backup job so that it protects less", "jobs"},
	"job.release_hold":        {"Resume retention after a suspicious backup", "jobs"},
	"job.release_hold_volume": {"Resume retention after a suspicious backup and accept its amount of new data as usual", "jobs"},
	"settings.console":        {"Turn off or reduce the backup of the console", "settings"},
	"agent.delete":            {"Remove agent", "agents"},
	"vmware.delete":           {"Remove ESXi host", "agents"},
	"vmware.create":           {"Add ESXi host or vCenter", "storage"},
	"vmware.proxy":            {"Change the proxy agent of a VMware host", "storage"},
	"vmware.proxies":          {"Change the further proxies of a vCenter", "storage"},
	"vmware.certificate":      {"Accept the new certificate of a VMware host", "storage"},
	"vmware.ssh_key":          {"Accept the SSH host key of a VMware host", "storage"},
	"storage.create":          {"Add storage target", "storage"},
	"storage.delete":          {"Remove storage target", "storage"},
	"user.delete":             {"Delete user", "users"},
	"four_eyes.off":           {"Turn off four-eyes approval", "settings"},
	"user.create":             {"Create a user who can approve", "users"},
	"user.role":               {"Give a user more rights", "users"},
	"user.password":           {"Reset the password of a user who can approve", "users"},
	"user.2fa_reset":          {"Reset the two-factor sign-in of a user who can approve", "users"},
	"settings.ldap":           {"Change LDAP sign-in", "settings"},
	"settings.sso":            {"Change single sign-on", "settings"},
	"settings.restore_to":     {"Let more roles restore onto another computer", "settings"},
	"job.disable":             {"Disable backup job", "jobs"},
	"group.delete":            {"Delete backup job for several agents", "jobs"},
	"group.disable":           {"Disable backup job for several agents", "jobs"},
	"group.update":            {"Change backup job for several agents so that it protects less", "jobs"},
	"repair.forget":           {"Repair and remove the backups that need the lost data", "jobs"},
	"storage.vm_delete":       {"Delete restore points of a VM", "storage"},
	"storage.backup_delete":   {"Delete restore points of a backup job", "storage"},
	"storage.free_versions":   {"Free hidden versions", "storage"},
	"backup.unlock":           {"Unlock a restore point", "storage"},
	"storage.repo_delete":     {"Delete a repository without restore points", "storage"},
	"missing.forget":          {"Remove backups missing from immutable storage from the console", "jobs"},
	"job.m365_ignore":         {"Ignore a Microsoft 365 item on later runs", "jobs"},
	"job.m365_remove":         {"Remove an account that is no longer in Microsoft 365 from the backups", "storage"},
	"files.restore":           {"Restore files into a new folder (FullZit)", "users"},
	"job.from_template":       {"Create backup job from template (API)", "jobs"},
}

// Title is an action's English title ("" for an unknown action).
func Title(action string) string { return Actions[action].Title }

// Expires is when a request made at requestedAt lapses.
func Expires(requestedAt time.Time) time.Time { return requestedAt.Add(TTL) }

// Policy unpacks the requested retention of a job.retention payload. A
// broken payload yields the zero policy (the former code discarded the
// error).
func Policy(payload json.RawMessage) repo.RetentionPolicy {
	var p repo.RetentionPolicy
	_ = json.Unmarshal(payload, &p)
	return p
}

// DeletesBackups reports whether carrying out a request of this action
// deletes backups (the approver then confirms their identity, like the
// requester).
func DeletesBackups(action string, payload json.RawMessage) bool {
	if action == "repair.forget" || action == "storage.vm_delete" || action == "storage.backup_delete" || action == "missing.forget" ||
		action == "storage.free_versions" || action == "backup.unlock" || action == "job.m365_remove" || action == "storage.repo_delete" {
		return true
	}
	if action != "agent.delete" {
		return false
	}
	// The remove dialog's choices, as the agent.delete payload sees them
	// (removalOpts in internal/server; "keep" keeps everything).
	var o struct {
		Backups string `json:"backups"`
	}
	return json.Unmarshal(payload, &o) == nil && o.Backups != "" && o.Backups != "keep"
}

// ChangeKey tells requests of one action and object apart when the
// object does not name the change (0.72 review R2-3): restore points or
// an empty repository of a storage target (named by the payload: the
// runs or the repository) and new users (object 0, named by user and
// role). Every other action keeps one pending request per object.
func ChangeKey(action, objectName string, payload json.RawMessage) string {
	switch action {
	case "storage.backup_delete", "storage.vm_delete", "storage.repo_delete":
		h := sha256.Sum256(payload)
		return hex.EncodeToString(h[:])
	case "user.create", "storage.create", "vmware.create":
		return strings.ToLower(objectName)
	case "job.from_template":
		// One pending request per template and agent (the object is the
		// template).
		var p struct {
			AgentID int64 `json:"agent_id"`
		}
		_ = json.Unmarshal(payload, &p)
		return strconv.FormatInt(p.AgentID, 10)
	}
	return ""
}

// Enabled interprets the four-eyes setting: when it cannot be read, it
// counts as on — a change that needs approval must not go through
// because the database or the stored value failed (fail-closed). The
// direction must never be reversed.
func Enabled(on bool, err error) bool {
	if err != nil {
		return true
	}
	return on
}
