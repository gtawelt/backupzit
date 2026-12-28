package server_test

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/agent"
	"github.com/max-zit/backupzit/internal/api"
	"github.com/max-zit/backupzit/internal/server"
)

// elsewhereEnv has one backup of every kind and computers of every sort to
// restore it to.
type elsewhereEnv struct {
	e        *env
	admin    *client
	operator *client
	restore  *client
	target   int64
	agents   map[string]int64
}

func newElsewhereEnv(t *testing.T) *elsewhereEnv {
	t.Helper()
	e := setup(t)
	t.Cleanup(server.UseConsoleHost("console-elsewhere"))
	x := &elsewhereEnv{e: e, admin: newClient(t, e), agents: map[string]int64{}}
	x.admin.login("admin", "admin-pass-123")
	x.target, _ = e.store.CreateTarget(e.ctx, server.Target{Name: "local", Kind: "local", URL: t.TempDir()})
	login := func(role string) *client {
		x.admin.do("POST", "/users", url.Values{"reauth_password": {"admin-pass-123"}, "username": {"u-" + role}, "role": {role}, "password": {"correct-horse-9"}, "password2": {"correct-horse-9"}})
		c := newClient(t, e)
		if !c.login("u-"+role, "correct-horse-9") {
			t.Fatal("login ", role)
		}
		return c
	}
	x.operator, x.restore = login("operator"), login("restore")
	return x
}

// enroll adds an agent; inv is what it reports of its hypervisor.
func (x *elsewhereEnv) enroll(t *testing.T, name, inv string) int64 {
	t.Helper()
	token, _, _ := x.e.store.CreateEnrollmentToken(x.e.ctx, 1e12)
	cfg, err := agent.Enroll(x.e.ctx, x.e.ts.URL, token, x.e.fp, "0.84.0")
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := x.e.pool.QueryRow(x.e.ctx, `SELECT id FROM agents WHERE uuid=$1`, cfg.AgentUUID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	req := api.PollRequest{Hostname: name, OS: "Debian GNU/Linux 13", Version: "0.84.0"}
	if inv != "" {
		req.Hypervisor = json.RawMessage(inv)
	}
	if err := x.e.store.TouchAgent(x.e.ctx, id, req, ""); err != nil {
		t.Fatal(err)
	}
	x.agents[name] = id
	return id
}

// backup records a finished backup of the agent.
func (x *elsewhereEnv) backup(t *testing.T, agentID int64, kind, details string) int64 {
	t.Helper()
	var id int64
	if err := x.e.pool.QueryRow(x.e.ctx, `INSERT INTO runs(agent_id, kind, trigger, status, repo_url, target_id, snapshot_id, details, started_at, finished_at)
		VALUES($1,$2,'manual','success','repo',$3,$5,NULLIF($4,'')::jsonb,now(),now()) RETURNING id`, agentID, kind, x.target, details, fmt.Sprintf("%s-%d", kind, agentID)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

const elsewhereWhy = "another computer than the one the backup is from"

func pveInv(node string, cluster bool, guests ...string) string {
	return fmt.Sprintf(`{"node":%q,"cluster":%v,"guests":[%s],"storage":["local"]}`, node, cluster, strings.Join(guests, ","))
}

// Audit N-3: whoever may restore must not reach every computer with it. Each
// way to start a restore refuses another computer, for each role without the
// permission; the own computer and one on the recovery medium stay open.
func TestRestoreElsewhereNeedsPermission(t *testing.T) {
	x := newElsewhereEnv(t)
	ct := `{"vmid":100,"name":"web","type":"qemu","node":"pve1"}`
	pc, pc2, rec := x.enroll(t, "pc-1", ""), x.enroll(t, "pc-2", ""), x.enroll(t, "pc-new", "")
	pve1, pve2, pve9 := x.enroll(t, "pve1", pveInv("pve1", true, ct)), x.enroll(t, "pve2", pveInv("pve2", true, ct)), x.enroll(t, "pve9", pveInv("pve9", false))
	proxy := x.enroll(t, "proxy", "")
	if _, err := x.e.pool.Exec(x.e.ctx, `UPDATE agents SET recovery=true WHERE id=$1`, rec); err != nil {
		t.Fatal(err)
	}
	vc := func(name string) int64 {
		inv := fmt.Sprintf(`{"platform":"vmware","node":%q,"guests":[],"storage":["ds1"]}`, name)
		id, err := x.e.store.CreateVMwareHost(x.e.ctx, server.VMwareHost{Name: name, Address: name + ".lab", Username: "u", Password: "p", ProxyAgentID: &proxy, RepoDir: "esxi-" + name, Inventory: json.RawMessage(inv)})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	vc1, vc2 := vc("vc1"), vc("vc2")

	files := x.backup(t, pc, "backup", "")
	image := x.backup(t, pc, "image-backup", "")
	system := x.backup(t, pc, "system-backup", "")
	sql := x.backup(t, pc, "sql-backup", "")
	vm := x.backup(t, pve1, "vm-backup", `{"guests":[{"vmid":100,"type":"qemu","name":"web","platform":"proxmox","disks":1}]}`)
	esx := x.backup(t, proxy, "vm-backup", `{"guests":[{"vmid":7,"type":"vm","name":"db","platform":"vmware","disks":1}]}`)
	if _, err := x.e.pool.Exec(x.e.ctx, `UPDATE runs SET vmware_host_id=$2 WHERE id=$1`, esx, vc1); err != nil {
		t.Fatal(err)
	}

	type dest struct {
		id      int64
		allowed bool
	}
	pcs := []dest{{pc, true}, {rec, true}, {pc2, false}, {pve1, false}}
	nodes := []dest{{pve1, true}, {pve2, true}, {pve9, false}}
	for _, way := range []struct {
		name, path string
		run        int64
		field      string
		form       url.Values
		to         []dest
	}{
		{"files", "restore", files, "agent_id", url.Values{"target": {"/r"}}, pcs},
		{"files, original place", "restore", files, "agent_id", url.Values{"mode": {"original"}}, pcs},
		{"ticked files", "files-pick-restore", files, "agent_id", url.Values{"target": {"/r"}, "sel": {"x"}}, pcs},
		{"files of an image", "files-restore", image, "agent_id", url.Values{"target": {"/r"}, "sel": {"x"}}, pcs},
		{"files of a VM", "vmfiles-restore", vm, "agent_id", url.Values{"vmid": {"100"}, "target": {"/r"}, "sel": {"x"}}, []dest{{pve1, true}, {rec, true}, {pve2, false}, {pc, false}}},
		{"image", "restore", image, "agent_id", url.Values{"kind": {"image"}, "target_disk": {"1"}, "confirm_erase": {"on"}}, pcs},
		{"system onto a disk", "restore", system, "disk_agent_id", url.Values{"kind": {"system"}, "mode": {"disk"}, "device": {"/dev/sdb"}, "confirm_erase": {"on"}}, pcs},
		{"system as a VM", "restore", system, "pve_agent_id", url.Values{"kind": {"system"}, "mode": {"pve-vm"}, "storage": {"local"}}, []dest{{pve1, false}, {pve9, false}}},
		{"database", "restore", sql, "agent_id", url.Values{"kind": {"sql"}, "database": {"db"}, "target_mode": {"original"}}, pcs},
		{"Microsoft 365", "files-m365-restore", files, "m365_agent_id", url.Values{"sel": {"x"}, "m365_to": {"own"}}, pcs},
		{"VM", "restore", vm, "agent_id", url.Values{"kind": {"vm"}, "vmid": {"100"}, "id_mode": {"next"}}, nodes},
		{"VM in place", "restore", vm, "agent_id", url.Values{"kind": {"vm"}, "vmid": {"100"}, "id_mode": {"original"}, "overwrite": {"on"}}, nodes},
		{"VM from the backup", "restore", vm, "agent_id", url.Values{"kind": {"vm"}, "vmid": {"100"}, "id_mode": {"instant"}}, nodes},
		{"VMware VM", "restore", esx, "vmware_host_id", url.Values{"kind": {"vm"}, "vmid": {"7"}, "id_mode": {"next"}}, []dest{{vc1, true}, {vc2, false}}},
		{"VMware VM from the backup", "restore", esx, "vmware_host_id", url.Values{"kind": {"vm"}, "vmid": {"7"}, "id_mode": {"instant"}}, []dest{{vc1, true}, {vc2, false}}},
	} {
		for _, d := range way.to {
			for who, c := range map[string]*client{"restore": x.restore, "operator": x.operator, "admin": x.admin} {
				f := url.Values{way.field: {fmt.Sprint(d.id)}}
				for k, v := range way.form {
					f[k] = v
				}
				_, loc, _ := c.do("POST", fmt.Sprintf("/runs/%d/%s", way.run, way.path), f)
				got, _ := url.QueryUnescape(loc)
				if refused := strings.Contains(got, elsewhereWhy); refused != (who != "admin" && !d.allowed) {
					t.Errorf("%s to %d as %s: %s", way.name, d.id, who, got)
				}
			}
		}
	}
	// Another hypervisor is always another computer.
	for who, c := range map[string]*client{"restore": x.restore, "operator": x.operator, "admin": x.admin} {
		_, loc, _ := c.do("POST", fmt.Sprintf("/runs/%d/restore", vm), url.Values{"kind": {"vm-cross"}, "vmid": {"100"}, "cross_target": {fmt.Sprintf("vmware:%d", vc1)}})
		if got, _ := url.QueryUnescape(loc); strings.Contains(got, elsewhereWhy) != (who != "admin") {
			t.Errorf("another hypervisor as %s: %s", who, got)
		}
	}
	// The REST API: the role of the token counts, also when an administrator
	// owns it.
	post := func(c *client, role string, to int64) (int, string) {
		return apiPost(t, x.e, apiToken(t, c, role), fmt.Sprintf("/api/v1/runs/%d/restore", files), fmt.Sprintf(`{"target":"/r","agent_id":%d}`, to))
	}
	for _, d := range pcs {
		// The allowed ones stop later: nobody can read this backup.
		if code, body := post(x.restore, "restore", d.id); code != 403 || strings.Contains(body, elsewhereWhy) == d.allowed {
			t.Errorf("API to %d: %d %s", d.id, code, body)
		}
	}
	if code, body := post(x.admin, "operator", pc2); code != 403 {
		t.Errorf("API, operator token of an administrator: %d %s", code, body)
	}
	if code, body := post(x.admin, "admin", pc2); code != 202 {
		t.Errorf("API, administrator: %d %s", code, body)
	}
	// Nothing refused was queued all the same.
	var n int
	if err := x.e.pool.QueryRow(x.e.ctx, `SELECT count(*) FROM runs r WHERE r.kind='restore' AND r.agent_id=$1`, pc2).Scan(&n); err != nil || n != 4 {
		t.Errorf("%d file restores on the other computer, want the administrator's 4 (%v)", n, err)
	}

	// The forms offer what is allowed, and say why the rest is missing.
	offers := func(c *client, path, field string, id int64) bool {
		_, _, page := c.do("GET", path, nil)
		_, rest, ok := strings.Cut(page, `name="`+field+`"`)
		sel, _, _ := strings.Cut(rest, "</select>")
		return ok && strings.Contains(sel, fmt.Sprintf(`value="%d"`, id))
	}
	run := func(id int64) string { return fmt.Sprintf("/runs/%d", id) }
	for _, o := range []struct {
		path, field string
		id          int64
		own         bool
	}{
		{run(files), "agent_id", pc, true}, {run(files), "agent_id", rec, true}, {run(files), "agent_id", pc2, false},
		{run(files) + "/files", "agent_id", pc, false}, // no files to tick: no form
		{run(vm), "agent_id", pve2, true}, {run(vm), "agent_id", pve9, false},
		{run(esx), "vmware_host_id", vc1, true}, {run(esx), "vmware_host_id", vc2, false},
	} {
		if got := offers(x.restore, o.path, o.field, o.id); got != o.own {
			t.Errorf("%s offers %s %d to a restore operator: %v", o.path, o.field, o.id, got)
		}
	}
	if !offers(x.admin, run(files), "agent_id", pc2) {
		t.Error("the administrator is not offered the other computer")
	}
	const note = "/docs/users#restore-elsewhere"
	if _, _, page := x.restore.do("GET", run(vm), nil); !strings.Contains(page, note) || strings.Contains(page, `id="cross-hypervisor"`) {
		t.Error("restore operator: no note, or another hypervisor offered")
	}
	if _, _, page := x.admin.do("GET", run(vm), nil); strings.Contains(page, note) || !strings.Contains(page, `id="cross-hypervisor"`) {
		t.Error("administrator: note shown, or no other hypervisor offered")
	}
}

// The files of a copy are from the computer of the copied job, not from the
// one that copied them; when nobody knows, only the permission helps.
func TestRestoreElsewhereOfACopy(t *testing.T) {
	x := newElsewhereEnv(t)
	pc, copier := x.enroll(t, "pc-1", ""), x.enroll(t, "copier", "")
	net, err := x.e.store.CreateTarget(x.e.ctx, server.Target{Name: "net", Kind: "s3", URL: "s3://127.0.0.1:1/b/p?tls=false", S3AccessKey: "a", S3SecretKey: "s"})
	if err != nil {
		t.Fatal(err)
	}
	src, err := x.e.store.CreateJob(x.e.ctx, server.Job{AgentID: pc, TargetID: net, Name: "files", Paths: []string{"/home"}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	cp, err := x.e.store.CreateJob(x.e.ctx, server.Job{AgentID: copier, TargetID: x.target, Name: "copy", Kind: "copy", SourceJobID: &src, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	id := x.backup(t, copier, "copy", "")
	if _, err := x.e.pool.Exec(x.e.ctx, `UPDATE runs SET job_id=$2, source_kind='files' WHERE id=$1`, id, cp); err != nil {
		t.Fatal(err)
	}
	refused := func(to int64) bool {
		t.Helper()
		_, loc, _ := x.restore.do("POST", fmt.Sprintf("/runs/%d/restore", id), url.Values{"agent_id": {fmt.Sprint(to)}, "target": {"/r"}})
		got, _ := url.QueryUnescape(loc)
		return strings.Contains(got, elsewhereWhy)
	}
	if refused(pc) || !refused(copier) {
		t.Errorf("copy: refused to its own computer %v, to the one that copied %v", refused(pc), refused(copier))
	}
	if _, err := x.e.pool.Exec(x.e.ctx, `UPDATE runs SET job_id=NULL WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if !refused(pc) || !refused(copier) {
		t.Error("a copy nobody knows the computer of was restored without the permission")
	}
}

// The setting extends the permission to further roles. Doing so asks for the
// password, and with four-eyes approval for a second administrator; taking
// it back works at once.
func TestRestoreElsewhereSetting(t *testing.T) {
	x := newElsewhereEnv(t)
	pc, pc2 := x.enroll(t, "pc-1", ""), x.enroll(t, "pc-2", "")
	id := x.backup(t, pc, "backup", "")
	refused := func(c *client) bool {
		t.Helper()
		_, loc, _ := c.do("POST", fmt.Sprintf("/runs/%d/restore", id), url.Values{"agent_id": {fmt.Sprint(pc2)}, "target": {"/r"}})
		got, _ := url.QueryUnescape(loc)
		return strings.Contains(got, elsewhereWhy)
	}
	set := func(c *client, role, pw string) string {
		t.Helper()
		_, loc, _ := c.do("POST", "/settings/restore-elsewhere", url.Values{"role": {role}, "reauth_password": {pw}})
		got, _ := url.QueryUnescape(loc)
		return got
	}
	state := func(what string, operator, restore bool) {
		t.Helper()
		if refused(x.operator) == operator || refused(x.restore) == restore {
			t.Errorf("%s: operator may %v, restore operator may %v", what, !refused(x.operator), !refused(x.restore))
		}
	}
	state("after the update", false, false)
	if set(x.admin, "operator", "wrong"); !refused(x.operator) {
		t.Error("extended without the password")
	}
	for _, bad := range []string{"", "viewer", "root"} {
		if got := set(x.admin, bad, "admin-pass-123"); !strings.Contains(got, "choose who may restore") {
			t.Errorf("role %q: %s", bad, got)
		}
	}
	set(x.operator, "operator", "correct-horse-9") // no right to the settings
	state("set by an operator", false, false)
	set(x.admin, "operator", "admin-pass-123")
	state("operators", true, false)
	// The role overview tells the truth of the setting.
	if _, _, page := x.admin.do("GET", "/users", nil); strings.Count(strings.SplitN(strings.SplitN(page, "Restore onto another computer than", 2)[1], "</tr>", 2)[0], `class="yes"`) != 2 {
		t.Error("the role overview does not show the setting")
	}
	set(x.admin, "restore", "admin-pass-123")
	state("everyone who may restore", true, true)
	set(x.admin, "admin", "") // fewer rights: no password
	state("administrators only", false, false)
	if _, _, page := x.admin.do("GET", "/audit", nil); !strings.Contains(page, "settings.restore_to") {
		t.Error("not in the audit log")
	}
	// Four eyes.
	x.admin.do("POST", "/users", url.Values{"reauth_password": {"admin-pass-123"}, "username": {"second"}, "role": {"admin"}, "password": {"correct-horse-9"}, "password2": {"correct-horse-9"}})
	second := newClient(t, x.e)
	second.login("second", "correct-horse-9")
	x.admin.do("POST", "/settings/four-eyes", url.Values{"four_eyes": {"on"}})
	if got := set(x.admin, "operator", "admin-pass-123"); !strings.Contains(got, "Waiting for approval") {
		t.Fatalf("four eyes: %s", got)
	}
	state("waiting for approval", false, false)
	var req int64
	if err := x.e.pool.QueryRow(x.e.ctx, `SELECT id FROM approvals WHERE action='settings.restore_to' AND status='pending'`).Scan(&req); err != nil {
		t.Fatal(err)
	}
	second.do("POST", fmt.Sprintf("/approvals/%d/approve", req), url.Values{"reauth_password": {"correct-horse-9"}})
	state("approved", true, false)
}
