package approvals

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/repo"
)

// TestPolicy pins the former server-internal Approval.Policy behaviour:
// the payload unpacks into a repo.RetentionPolicy, and a broken payload
// yields the zero policy (the error was discarded).
func TestPolicy(t *testing.T) {
	for _, c := range []struct {
		payload string
		want    repo.RetentionPolicy
	}{
		{`{"keep_last":3,"keep_daily":7,"keep_weekly":4,"keep_monthly":12,"keep_yearly":2}`,
			repo.RetentionPolicy{KeepLast: 3, KeepDaily: 7, KeepWeekly: 4, KeepMonthly: 12, KeepYearly: 2}},
		{`{}`, repo.RetentionPolicy{}},
		{`not json`, repo.RetentionPolicy{}},
		{``, repo.RetentionPolicy{}},
		{`{"keep_last":"x"}`, repo.RetentionPolicy{}},
	} {
		if got := Policy(json.RawMessage(c.payload)); got != c.want {
			t.Errorf("payload %q: got %+v, want %+v", c.payload, got, c.want)
		}
	}
	if got := Policy(nil); got != (repo.RetentionPolicy{}) {
		t.Errorf("nil payload: got %+v, want zero", got)
	}
}

// TestExpires pins RequestedAt plus the 7-day TTL.
func TestExpires(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)
	if got, want := Expires(at), at.Add(7*24*time.Hour); !got.Equal(want) {
		t.Errorf("Expires: got %v, want %v", got, want)
	}
	if TTL != 7*24*time.Hour {
		t.Errorf("TTL: got %v, want 168h", TTL)
	}
}

// TestEnabledFourEyes pins the fail-closed fourEyes semantics: a read
// error of the setting counts as ON (true), never as off.
func TestEnabledFourEyes(t *testing.T) {
	if !Enabled(false, errors.New("database gone")) {
		t.Error("read error must count as on (fail-closed)")
	}
	if !Enabled(true, nil) {
		t.Error("on + no error must be true")
	}
	if Enabled(false, nil) {
		t.Error("off + no error must be false")
	}
}

// TestDeletesBackups pins the former server-internal classification,
// including the agent.delete payload rule (backups set and not "keep").
func TestDeletesBackups(t *testing.T) {
	for _, c := range []struct {
		action, payload string
		want            bool
	}{
		{"repair.forget", `{}`, true},
		{"storage.vm_delete", `{}`, true},
		{"storage.backup_delete", `{}`, true},
		{"missing.forget", `{}`, true},
		{"storage.free_versions", `{}`, true},
		{"storage.repo_delete", `{}`, true},
		{"job.delete", `{}`, false},
		{"user.delete", `{}`, false},
		{"agent.delete", `{"backups":"all"}`, true},
		{"agent.delete", `{"backups":"last"}`, true},
		{"agent.delete", `{"backups":"keep"}`, false},
		{"agent.delete", `{"backups":""}`, false},
		{"agent.delete", `{}`, false},
		{"agent.delete", `not json`, false},
	} {
		if got := DeletesBackups(c.action, json.RawMessage(c.payload)); got != c.want {
			t.Errorf("%s %s: got %v, want %v", c.action, c.payload, got, c.want)
		}
	}
}

// TestChangeKey pins the former approvalChangeKey rules.
func TestChangeKey(t *testing.T) {
	payload := json.RawMessage(`{"runs":[1,2]}`)
	k1 := ChangeKey("storage.backup_delete", "", payload)
	k2 := ChangeKey("storage.vm_delete", "", payload)
	k3 := ChangeKey("storage.repo_delete", "", payload)
	if k1 == "" || k1 != k2 || k1 != k3 {
		t.Errorf("storage deletes share the payload hash: %q %q %q", k1, k2, k3)
	}
	if got := ChangeKey("storage.backup_delete", "", json.RawMessage(`{"runs":[3]}`)); got == k1 {
		t.Error("different payload must give a different key")
	}
	if got, want := ChangeKey("storage.create", "Office NAS", nil), "office nas"; got != want {
		t.Errorf("storage.create: got %q, want %q", got, want)
	}
	if got, want := ChangeKey("vmware.create", "ESX-01", nil), "esx-01"; got != want {
		t.Errorf("vmware.create: got %q, want %q", got, want)
	}
	if got, want := ChangeKey("user.create", "Bob@Example.COM", nil), "bob@example.com"; got != want {
		t.Errorf("user.create: got %q, want %q", got, want)
	}
	if got := ChangeKey("job.delete", "x", payload); got != "" {
		t.Errorf("other actions: got %q, want empty", got)
	}
	if got, want := ChangeKey("job.from_template", "tpl", json.RawMessage(`{"agent_id":42,"template_id":7}`)), "42"; got != want {
		t.Errorf("job.from_template: got %q, want %q", got, want)
	}
}

// TestTitle pins every action title and permission of the former
// server-internal approvalActions map (moved verbatim).
func TestTitle(t *testing.T) {
	want := map[string]struct{ title, perm string }{
		"job.delete":            {"Delete backup job", "jobs"},
		"job.retention":         {"Shorten retention", "jobs"},
		"job.update":            {"Change backup job so that it protects less", "jobs"},
		"job.release_hold":      {"Resume retention after a suspicious backup", "jobs"},
		"agent.delete":          {"Remove agent", "agents"},
		"vmware.delete":         {"Remove ESXi host", "agents"},
		"vmware.create":         {"Add ESXi host or vCenter", "storage"},
		"vmware.proxy":          {"Change the proxy agent of a VMware host", "storage"},
		"vmware.proxies":        {"Change the further proxies of a vCenter", "storage"},
		"vmware.certificate":    {"Accept the new certificate of a VMware host", "storage"},
		"vmware.ssh_key":        {"Accept the SSH host key of a VMware host", "storage"},
		"storage.create":        {"Add storage target", "storage"},
		"storage.delete":        {"Remove storage target", "storage"},
		"user.delete":           {"Delete user", "users"},
		"four_eyes.off":         {"Turn off four-eyes approval", "settings"},
		"user.create":           {"Create a user who can approve", "users"},
		"user.role":             {"Give a user more rights", "users"},
		"user.password":         {"Reset the password of a user who can approve", "users"},
		"user.2fa_reset":        {"Reset the two-factor sign-in of a user who can approve", "users"},
		"settings.ldap":         {"Change LDAP sign-in", "settings"},
		"settings.sso":          {"Change single sign-on", "settings"},
		"job.disable":           {"Disable backup job", "jobs"},
		"group.delete":          {"Delete backup job for several agents", "jobs"},
		"group.disable":         {"Disable backup job for several agents", "jobs"},
		"group.update":          {"Change backup job for several agents so that it protects less", "jobs"},
		"repair.forget":         {"Repair and remove the backups that need the lost data", "jobs"},
		"storage.vm_delete":     {"Delete restore points of a VM", "storage"},
		"storage.backup_delete": {"Delete restore points of a backup job", "storage"},
		"storage.free_versions": {"Free hidden versions", "storage"},
		"storage.repo_delete":   {"Delete a repository without restore points", "storage"},
		"missing.forget":        {"Remove backups missing from immutable storage from the console", "jobs"},
		"job.m365_ignore":       {"Ignore a Microsoft 365 item on later runs", "jobs"},
		"job.from_template":     {"Create backup job from template (API)", "jobs"},

		"job.release_hold_volume": {"Resume retention after a suspicious backup and accept its amount of new data as usual", "jobs"},
		"settings.console":        {"Turn off or reduce the backup of the console", "settings"},
		"backup.unlock":           {"Unlock a restore point", "storage"},
		"job.m365_remove":         {"Remove an account that is no longer in Microsoft 365 from the backups", "storage"},
		"files.restore":           {"Restore files into a new folder (FullZit)", "users"},
		"settings.restore_to":     {"Let more roles restore onto another computer", "settings"},
	}
	if len(Actions) != len(want) {
		t.Errorf("Actions has %d entries, want %d", len(Actions), len(want))
	}
	for action, w := range want {
		if got := Title(action); got != w.title {
			t.Errorf("%s title: got %q, want %q", action, got, w.title)
		}
		info, ok := Actions[action]
		if !ok || info.Perm != w.perm {
			t.Errorf("%s perm: got %+v (ok=%v), want %q", action, info, ok, w.perm)
		}
	}
	if got := Title("unknown.action"); got != "" {
		t.Errorf("unknown action title: got %q, want empty", got)
	}
}
