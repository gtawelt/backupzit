package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/server"
)

// The way of a computer to "ready", one step after the other, and back when
// the credentials of the storage change. The page, the API, the metrics
// and the dashboard always say the same.
func TestRecoveryReadiness(t *testing.T) {
	e := setup(t)
	ctx := e.ctx
	const recoveryKey, sshPassword = "recovery-key-of-the-storage-1", "ssh-pass-of-the-storage-1"
	target, err := e.store.CreateTarget(ctx, server.Target{Name: "nas", Kind: "sftp", URL: "sftp://bz@10.0.0.9/backups", SFTPPassword: sshPassword, SFTPHostKey: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", RecoveryKey: recoveryKey, Encrypted: true, AgentsOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	a := enrollAs(t, e, "web1", "Debian GNU/Linux 12")
	enrollAs(t, e, "mac1", "macOS 15.1")
	admin := newClient(t, e)
	if !admin.login("admin", "admin-pass-123") {
		t.Fatal("login")
	}
	tok := apiToken(t, admin, "viewer")
	type entry struct {
		Agent, State, Access string
		Reasons              []string
		Backup               *struct {
			RunID  int64 `json:"run_id"`
			Target string
		}
	}
	read := func(path string) string {
		t.Helper()
		resp, body := apiRequest(t, e, tok, "GET", path, "", "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, body)
		}
		return body
	}
	want := func(step, state, access string, reasons ...string) {
		t.Helper()
		body := read("/api/v1/recovery-readiness")
		var list []entry
		if err := json.Unmarshal([]byte(body), &list); err != nil || len(list) != 2 {
			t.Fatalf("%s: %v %s", step, err, body)
		}
		for _, secret := range []string{recoveryKey, sshPassword, "sftp://", "10.0.0.9"} {
			if strings.Contains(body, secret) {
				t.Errorf("%s: the answer names %q", step, secret)
			}
		}
		if m := list[0]; m.Agent != "mac1" || m.State != "not_ready" || !slices.Equal(m.Reasons, []string{"no_recovery_medium"}) {
			t.Errorf("%s: the Mac: %+v", step, m)
		}
		m := list[1]
		if m.State != state || m.Access != access || !slices.Equal(m.Reasons, reasons) {
			t.Errorf("%s: %+v, want %s %q %v", step, m, state, access, reasons)
		}
		ready := 0
		if state == "ready" {
			ready = 1
		}
		if x := fmt.Sprintf("backupzit_recovery_ready{agent_id=\"%d\",agent=\"web1\"} %d\n", a.ID, ready); !strings.Contains(read("/api/v1/metrics"), x) {
			t.Errorf("%s: the metrics lack %s", step, x)
		}
		if _, _, page := admin.do("GET", "/", nil); !strings.Contains(page, fmt.Sprintf("<b>%d / 2</b>", ready)) {
			t.Errorf("%s: the dashboard does not count %d of 2", step, ready)
		}
		_, _, page := admin.do("GET", "/recovery", nil)
		row := page[strings.Index(page, fmt.Sprintf(`/agents#agent-%d">web1`, a.ID)):]
		row = row[:strings.Index(row, "</tr>")]
		word := map[string]string{"ready": "ready", "limited": "limited", "unknown": "unknown", "not_ready": "not ready"}[state]
		if !strings.Contains(row, "</i>"+word+"<") || strings.Count(row, "<li><a href=") != len(reasons) {
			t.Errorf("%s: the page says %s", step, row)
		}
	}

	want("without a backup", "not_ready", "", "no_machine_backup")
	job, err := e.store.CreateJob(ctx, server.Job{Kind: server.JobSystem, AgentID: a.ID, TargetID: target, Name: "web1 system"})
	if err != nil {
		t.Fatal(err)
	}
	run := func(kind, repoID, status string) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, `INSERT INTO runs(agent_id, job_id, target_id, kind, status, trigger, repo_url, snapshot_id, repo_id, queued_at, started_at, finished_at)
			VALUES($1, $2, $3, $4, $5, 'manual', 'sftp://bz@10.0.0.9/backups/web1', 'aabbccdd', $6, now(), now(), now())`, a.ID, job, target, kind, status, repoID); err != nil {
			t.Fatal(err)
		}
	}
	id1, id2 := strings.Repeat("1", 32), strings.Repeat("2", 32)
	run("system-backup", "", "success")
	want("first backup of an old agent", "not_ready", "", "no_access", "not_tested", "repository_unnamed")
	run("system-backup", id1, "success")
	want("the repository has a name", "not_ready", "", "no_access", "not_tested")

	sheet := func() {
		t.Helper()
		if code, _, body := admin.do("POST", fmt.Sprintf("/targets/%d/recovery-sheet", target), url.Values{"confirm": {"1"}, "reauth_password": {"admin-pass-123"}}); code != http.StatusOK || !strings.Contains(body, recoveryKey) {
			t.Fatalf("recovery sheet: %d %.200s", code, body)
		}
	}
	sheet()
	want("a sheet was issued", "unknown", "sheet", "not_tested")
	run("verify", "", "success")
	want("tested", "ready", "sheet")
	run("verify", "", "failed")
	want("a test failed", "not_ready", "sheet", "restore_test_failed")
	run("verify", "", "success")

	pack := func() {
		t.Helper()
		const pass = "Blue harbor 47 violins!"
		if code, _, body := admin.do("POST", "/recovery/access-package", url.Values{"reauth_password": {"admin-pass-123"}, "passphrase": {pass}, "passphrase2": {pass},
			"repo": {fmt.Sprintf("%d|sftp://bz@10.0.0.9/backups/web1", target)}}); code != http.StatusOK || strings.Contains(body, "<html") {
			t.Fatalf("access package: %d %.300s", code, body)
		}
	}
	pack()
	want("a package holds it", "ready", "package")
	run("system-backup", id2, "success")
	want("the repository was made anew", "ready", "sheet")
	if _, err := e.pool.Exec(ctx, `DELETE FROM settings WHERE key='recovery_sheets'`); err != nil {
		t.Fatal(err)
	}
	want("only the package of the old repository", "not_ready", "outdated", "access_outdated")
	pack()
	want("a new package", "ready", "package")

	// The settings hold fingerprints of secrets: never in the clear.
	sheet()
	var raw string
	if err := e.pool.QueryRow(ctx, `SELECT value::text FROM settings WHERE key='recovery_sheets'`).Scan(&raw); err != nil || !strings.HasPrefix(raw, `"enc:`) {
		t.Errorf("recovery_sheets is stored as %.40s (%v)", raw, err)
	}

	if _, err := e.pool.Exec(ctx, `UPDATE storage_targets SET url='sftp://bz@10.0.0.10/backups' WHERE id=$1`, target); err != nil {
		t.Fatal(err)
	}
	want("the storage moved", "not_ready", "outdated", "access_outdated")

	// The backups go to another folder of the target: a package of the old
	// folder opens only the old state.
	if _, err := e.pool.Exec(ctx, `UPDATE storage_targets SET url='sftp://bz@10.0.0.9/backups' WHERE id=$1`, target); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `DELETE FROM settings WHERE key='recovery_sheets'`); err != nil {
		t.Fatal(err)
	}
	want("moved back", "ready", "package")
	if _, err := e.pool.Exec(ctx, `INSERT INTO runs(agent_id, job_id, target_id, kind, status, trigger, repo_url, snapshot_id, repo_id, queued_at, started_at, finished_at)
		VALUES($1, $2, $3, 'system-backup', 'success', 'manual', 'sftp://bz@10.0.0.9/backups/web1-new', 'aabbccdd', $4, now(), now(), now())`, a.ID, job, target, id2); err != nil {
		t.Fatal(err)
	}
	want("another folder", "not_ready", "", "no_access")
}
