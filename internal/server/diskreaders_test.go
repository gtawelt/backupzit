package server_test

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/agent"
	"github.com/max-zit/backupzit/internal/api"
	"github.com/max-zit/backupzit/internal/server"
)

// A VM job can set how many changed areas of a virtual disk a Hyper-V
// backup reads at once (empty: automatic). The number is kept, shown in
// the edit form, sent to the agent with the run; an edit without the field
// keeps it, an empty field returns to automatic, and values outside 0 to
// 32 are refused.
func TestDiskReadersOption(t *testing.T) {
	e := setup(t)
	ctx := e.ctx
	target, _ := e.store.CreateTarget(ctx, server.Target{Name: "local", Kind: "local", URL: t.TempDir()})
	token, _, _ := e.store.CreateEnrollmentToken(ctx, time.Hour)
	if _, err := agent.Enroll(ctx, e.ts.URL, token, e.fp, "0.53.0"); err != nil {
		t.Fatal(err)
	}
	agents, _ := e.store.ListAgents(ctx)
	inv := `{"platform":"hyperv","node":"HV1","guests":[{"vmid":1000000001,"id":"guid-fs","name":"filesrv","type":"vm","node":"HV1","status":"running"}],"storage":["D:/VMs"]}`
	if err := e.store.TouchAgent(ctx, agents[0].ID, api.PollRequest{Hostname: "HV1", OS: "Windows Server 2025", Hypervisor: json.RawMessage(inv)}, ""); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, e)
	c.login("admin", "admin-pass-123")
	if _, _, page := c.do("GET", "/jobs", nil); !strings.Contains(page, `name="disk_readers"`) {
		t.Error("the job form has no Disk areas read at once field")
	}
	create := func(n string) string {
		_, loc, _ := c.do("POST", "/jobs", url.Values{"name": {"hyper-v " + n}, "agent_id": {fmt.Sprint(agents[0].ID)}, "target_id": {fmt.Sprint(target)},
			"kind": {"vm"}, "vm_mode": {"all"}, "disk_readers": {n}, "sched_kind": {"manual"}})
		msg, _ := url.QueryUnescape(loc)
		return msg
	}
	for _, bad := range []string{"33", "-1", "many"} {
		if loc := create(bad); !strings.Contains(loc, "0 (automatic) to 32") {
			t.Fatalf("%s accepted: %s", bad, loc)
		}
	}
	if loc := create("16"); !strings.Contains(loc, "/jobs/") || strings.Contains(loc, "err=") {
		t.Fatalf("create: %s", loc)
	}
	jobs, _ := e.store.ListJobs(ctx)
	j := jobs[0]
	if j.Options.DiskReaders != 16 {
		t.Fatalf("stored %d", j.Options.DiskReaders)
	}
	if _, _, page := c.do("GET", fmt.Sprintf("/jobs/%d/edit", j.ID), nil); !strings.Contains(page, `name="disk_readers" min="0" max="32" value="16"`) {
		t.Error("the edit form does not show the number")
	}
	c.do("POST", fmt.Sprintf("/jobs/%d/edit", j.ID), url.Values{"name": {j.Name}, "vm_mode": {"all"}, "sched_kind": {"manual"}})
	if x, _ := e.store.GetJob(ctx, j.ID); x.Options.DiskReaders != 16 {
		t.Fatalf("an edit without the field changed it to %d", x.Options.DiskReaders)
	}
	rid, _ := e.store.QueueBackup(ctx, j.ID, "manual")
	if _, err := e.store.ClaimRun(ctx, agents[0].ID); err != nil {
		t.Fatal(err)
	}
	ar, err := e.srv.APIRun(ctx, rid)
	if err != nil {
		t.Fatal(err)
	}
	if ar.Repository.DiskReaders != 16 {
		t.Errorf("run for the agent: %d readers", ar.Repository.DiskReaders)
	}
	c.do("POST", fmt.Sprintf("/jobs/%d/edit", j.ID), url.Values{"name": {j.Name}, "vm_mode": {"all"}, "disk_readers": {""}, "sched_kind": {"manual"}})
	if x, _ := e.store.GetJob(ctx, j.ID); x.Options.DiskReaders != 0 {
		t.Fatalf("an empty field left %d", x.Options.DiskReaders)
	}
}
