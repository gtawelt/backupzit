package server_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/server"
	"github.com/max-zit/backupzit/internal/server/auditchain"
)

// testAuditKey is the chain key that setup's secrets key (32 bytes of 7)
// derives in UseSecretKey.
func testAuditKey() []byte {
	m := hmac.New(sha256.New, bytes.Repeat([]byte{7}, 32))
	m.Write([]byte("backupzit audit chain"))
	return m.Sum(nil)
}

// insertOldAudit writes n chained audit entries at the given time, as the
// console wrote them then, and returns the last entry's ID.
func insertOldAudit(t *testing.T, e *env, at time.Time, n int) int64 {
	t.Helper()
	var prev string
	var last int64
	for i := 0; i < n; i++ {
		var id int64
		if err := e.pool.QueryRow(e.ctx, `SELECT nextval(pg_get_serial_sequence('audit_log','id'))`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		hash := auditchain.Hash(testAuditKey(), id, at, "admin", "login", "old entry", "10.0.0.1", prev)
		if _, err := e.pool.Exec(e.ctx, `INSERT INTO audit_log(id, at, username, action, detail, remote, prev_hash, hash)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, id, at, "admin", "login", "old entry", "10.0.0.1", prev, hash); err != nil {
			t.Fatal(err)
		}
		prev, last = hash, id
	}
	return last
}

func testAgentID(t *testing.T, e *env) int64 {
	t.Helper()
	name := fmt.Sprintf("ret-%d", time.Now().UnixNano())
	var id int64
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO agents(uuid, secret_hash, hostname, repo_dir, os, arch, version, last_seen_at)
		VALUES($1,'x',$2,$3,'linux','amd64','1',now()) RETURNING id`, name, name, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func testRunRow(t *testing.T, e *env, agent int64, status string, finished *time.Time, recoverOf *int64) int64 {
	t.Helper()
	var id int64
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO runs(agent_id, kind, trigger, status, repo_url, started_at, finished_at, recover_of)
		VALUES($1,'backup','manual',$2,'repo',now(),$3,$4) RETURNING id`, agent, status, finished, recoverOf).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// RET-01: the default is unlimited. With days = 0 the cleanup deletes
// nothing (no run, no audit entry, no anchor), however old the data is.
func TestHistoryRetentionDefaultUnlimited(t *testing.T) {
	e := setup(t)
	ctx := e.ctx
	h, err := e.store.HistoryRetention(ctx)
	if err != nil || h.Days != 0 || h.Anchor.ID != 0 {
		t.Fatalf("default retention: %+v, %v", h, err)
	}
	if err := e.store.SetHistoryRetention(ctx, -1); err == nil {
		t.Error("a negative number of days was accepted")
	}
	if err := e.store.SetHistoryRetention(ctx, 3651); err == nil {
		t.Error("more than 3650 days was accepted")
	}
	agent := testAgentID(t, e)
	old := time.Now().Add(-400 * 24 * time.Hour).UTC().Truncate(time.Microsecond)
	run := testRunRow(t, e, agent, "success", &old, nil)
	insertOldAudit(t, e, old, 1)
	res, err := e.store.PruneHistory(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if res.Days != 0 || res.Runs != 0 || res.Audit != 0 || res.Anchor.ID != 0 {
		t.Fatalf("unlimited retention deleted something: %+v", res)
	}
	var runs int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM runs WHERE id=$1`, run).Scan(&runs); err != nil || runs != 1 {
		t.Errorf("the old run was deleted although the retention is unlimited (count %d, %v)", runs, err)
	}
	var audit int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log`).Scan(&audit); err != nil || audit != 1 {
		t.Errorf("audit entries were deleted although the retention is unlimited (count %d, %v)", audit, err)
	}
	if h, err := e.store.HistoryRetention(ctx); err != nil || h.Anchor.ID != 0 {
		t.Errorf("unlimited retention wrote an anchor: %+v, %v", h, err)
	}
}

// RET-02/RET-03: with a period set, only entries older than it go, runs
// leave no dangling references, and the audit chain stays green from the
// anchor (the last removed entry) on.
func TestHistoryRetentionPrunesOldEntries(t *testing.T) {
	e := setup(t)
	ctx := e.ctx
	e.srv.StartAuditChain(ctx, t.TempDir())
	oldAt := time.Now().Add(-30 * 24 * time.Hour).UTC().Truncate(time.Microsecond)
	oldLast := insertOldAudit(t, e, oldAt, 4)
	for i := 0; i < 3; i++ {
		if _, err := e.store.AppendAudit(ctx, "admin", "login", "current", "10.0.0.2"); err != nil {
			t.Fatal(err)
		}
	}
	if v := e.store.VerifyAudit(ctx); !v.OK || v.Entries != 7 {
		t.Fatalf("initial chain: %+v", v)
	}

	agent := testAgentID(t, e)
	now := time.Now()
	old := now.Add(-30 * 24 * time.Hour)
	newer := now.Add(-time.Hour)
	oldRun := testRunRow(t, e, agent, "success", &old, nil)
	oldRun2 := testRunRow(t, e, agent, "failed", &old, nil)
	newRun := testRunRow(t, e, agent, "success", &newer, &oldRun)
	activeRun := testRunRow(t, e, agent, "running", nil, nil)
	if _, err := e.pool.Exec(ctx, `INSERT INTO agent_removals(agent_id, run_id, backups, requested_by) VALUES($1,$2,'all','admin')`, agent, oldRun); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO run_logs(run_id, data) VALUES($1,'log')`, oldRun); err != nil {
		t.Fatal(err)
	}

	if err := e.store.SetHistoryRetention(ctx, 7); err != nil {
		t.Fatal(err)
	}
	res, err := e.store.PruneHistory(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Days != 7 || res.Runs != 2 || res.Audit != 4 {
		t.Fatalf("pruned %+v, want days 7, 2 runs, 4 audit entries", res)
	}
	if res.Anchor.ID != oldLast {
		t.Errorf("anchor ID = %d, want the last old entry %d", res.Anchor.ID, oldLast)
	}
	h, err := e.store.HistoryRetention(ctx)
	if err != nil || h.Days != 7 || h.Anchor.ID != oldLast || h.Anchor.Hash == "" || h.Anchor.At.IsZero() || h.Anchor.Sig == "" {
		t.Errorf("stored retention/anchor: %+v, %v", h, err)
	}

	rows, err := e.pool.Query(ctx, `SELECT id FROM runs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var live []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		live = append(live, id)
	}
	rows.Close()
	if len(live) != 2 || live[0] != newRun || live[1] != activeRun {
		t.Errorf("runs left: %v, want [%d %d] (the old %d and %d deleted, the running one kept)", live, newRun, activeRun, oldRun, oldRun2)
	}
	var nulled int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM runs WHERE id=$1 AND recover_of IS NULL`, newRun).Scan(&nulled); err != nil || nulled != 1 {
		t.Errorf("recover_of still points at the deleted run: count %d, %v", nulled, err)
	}
	// No reference left dangling after the run deletion.
	var dangling int
	if err := e.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM runs r WHERE r.recover_of IS NOT NULL AND NOT EXISTS (SELECT 1 FROM runs x WHERE x.id=r.recover_of)) + (SELECT count(*) FROM agent_removals a WHERE NOT EXISTS (SELECT 1 FROM runs x WHERE x.id=a.run_id))`).Scan(&dangling); err != nil || dangling != 0 {
		t.Errorf("%d dangling run references, %v", dangling, err)
	}
	var logs int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM run_logs WHERE run_id=$1`, oldRun).Scan(&logs); err != nil || logs != 0 {
		t.Errorf("run_logs of the deleted run not removed: %d, %v", logs, err)
	}

	// The chain check starts at the anchor and stays green.
	if v := e.store.VerifyAudit(ctx); !v.OK || v.Entries != 3 {
		t.Fatalf("chain after the trim: %+v", v)
	}
	if _, err := e.store.AppendAudit(ctx, "admin", "login", "after trim", "10.0.0.3"); err != nil {
		t.Fatal(err)
	}
	if v := e.store.VerifyAudit(ctx); !v.OK || v.Entries != 4 {
		t.Fatalf("chain after an entry appended onto the anchor: %+v", v)
	}

	// A second pass has nothing left to do and leaves the anchor alone.
	res2, err := e.store.PruneHistory(ctx, now)
	if err != nil || res2.Runs != 0 || res2.Audit != 0 || res2.Anchor.ID != 0 {
		t.Errorf("second pass: %+v, %v", res2, err)
	}
	if v := e.store.VerifyAudit(ctx); !v.OK {
		t.Errorf("chain after the second pass: %+v", v)
	}
	// A forged anchor (database write without the key) is rejected.
	if _, err := e.pool.Exec(ctx, `UPDATE history_retention SET audit_anchor_hash='deadbeef' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if v := e.store.VerifyAudit(ctx); v.OK || !strings.Contains(v.Problem, "anchor") {
		t.Errorf("a forged anchor was accepted: %+v", v)
	}
}

// A run whose restore point is still on the storage stays, however old it is:
// without it the console could neither restore nor unlock it.
func TestHistoryRetentionKeepsRestorePoints(t *testing.T) {
	e := setup(t)
	agent := testAgentID(t, e)
	target, err := e.store.CreateTarget(e.ctx, server.Target{Name: "disk", Kind: "local", URL: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old := now.Add(-400 * 24 * time.Hour)
	run := func(snapshot string, expired bool) int64 {
		t.Helper()
		id := testRunRow(t, e, agent, "success", &old, nil)
		if _, err := e.pool.Exec(e.ctx, `UPDATE runs SET snapshot_id=$2, expired=$3, target_id=$4 WHERE id=$1`, id, snapshot, expired, target); err != nil {
			t.Fatal(err)
		}
		return id
	}
	there, gone, none, locked := run("a1", false), run("a2", true), run("", false), run("a3", true)
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO snapshot_locks(lead, run_id, target_id, repo_url, snapshot_id, locked_by) VALUES(1,$1,$2,'repo','a3','admin')`, locked, target); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetHistoryRetention(e.ctx, 30); err != nil {
		t.Fatal(err)
	}
	if res, err := e.store.PruneHistory(e.ctx, now); err != nil || res.Runs != 2 {
		t.Errorf("deleted %d runs, want 2 (%v)", res.Runs, err)
	}
	for id, want := range map[int64]bool{there: true, gone: false, none: false, locked: true} {
		var ok bool
		if err := e.pool.QueryRow(e.ctx, `SELECT EXISTS(SELECT 1 FROM runs WHERE id=$1)`, id).Scan(&ok); err != nil || ok != want {
			t.Errorf("run %d kept: %v, want %v (%v)", id, ok, want, err)
		}
	}
}

// RET-04: migration 086 is idempotent: running it again on a database that
// already has the table and a changed setting keeps the setting and the
// single row.
func TestRetentionMigrationIdempotent(t *testing.T) {
	e := setup(t)
	ctx := e.ctx
	if err := e.store.SetHistoryRetention(ctx, 30); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("migrations/086_retention.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, string(b)); err != nil {
		t.Fatalf("re-running 086_retention.sql: %v", err)
	}
	h, err := e.store.HistoryRetention(ctx)
	if err != nil || h.Days != 30 {
		t.Errorf("the migration reset the setting: %+v, %v", h, err)
	}
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM history_retention`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d retention rows after the re-run, %v", n, err)
	}
}

// The setting is editable in the console (Settings -> History retention).
func TestSettingsHistoryRetention(t *testing.T) {
	e := setup(t)
	admin := newClient(t, e)
	admin.login("admin", "admin-pass-123")
	_, _, body := admin.do("GET", "/settings/history", nil)
	if !strings.Contains(body, "History retention") || !strings.Contains(body, `name="days"`) {
		t.Fatalf("settings page has no retention form: %.300s", body)
	}
	if _, loc, _ := admin.do("POST", "/settings/history", url.Values{"days": {"14"}}); !strings.Contains(loc, "msg=") {
		t.Fatalf("saving the retention: %s", loc)
	}
	if h, err := e.store.HistoryRetention(e.ctx); err != nil || h.Days != 14 {
		t.Errorf("stored retention: %+v, %v", h, err)
	}
	if _, loc, _ := admin.do("POST", "/settings/history", url.Values{"days": {"-1"}}); !strings.Contains(loc, "err=") {
		t.Errorf("a negative retention was accepted: %s", loc)
	}
	if h, _ := e.store.HistoryRetention(e.ctx); h.Days != 14 {
		t.Errorf("the invalid value changed the setting: %d", h.Days)
	}
	if _, _, body := admin.do("GET", "/settings/history", nil); !strings.Contains(body, `value="14"`) {
		t.Error("the page does not show the stored number of days")
	}
}
