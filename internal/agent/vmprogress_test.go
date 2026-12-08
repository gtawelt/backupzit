package agent

import (
	"context"
	"testing"

	"github.com/max-zit/backupzit/internal/api"
	"github.com/max-zit/backupzit/internal/repo"
)

// #44: the progress of a VM backup names the VM it is on and lists the
// VMs finished, with their result; a finished run reports nothing more.
func TestVMProgress(t *testing.T) {
	a := &Agent{}
	ctx := withRunID(context.Background(), 7)
	a.runStarted(api.Run{ID: 7, Kind: api.KindVMBackup})
	a.vmStarted(ctx, "db", 3)
	a.vmFinished(ctx, "db", true)
	a.vmStarted(ctx, "web", 3)
	p := a.runProgress()
	if len(p) != 1 || p[0].VM != "web" || p[0].VMsDone != 1 || p[0].VMsTotal != 3 || len(p[0].VMsFinished) != 1 || !p[0].VMsFinished[0].Failed {
		t.Fatalf("progress %+v", p)
	}
	a.vmFinished(ctx, "web", false)
	if p := a.runProgress(); p[0].VM != "" || p[0].VMsDone != 2 || p[0].VMsFinished[1].Failed {
		t.Fatalf("after web: %+v", p)
	}
	a.vmFinished(withRunID(context.Background(), 8), "other", false) // another run: ignored
	a.runFinished(7, api.RunResult{Status: api.StatusSuccess})
	if p := a.runProgress(); len(p) != 0 {
		t.Fatalf("finished run still reports %+v", p)
	}
}

// Freeing space after a backup reports its steps with their counts to the
// console and the tray, which then show it instead of the backup's 100 %;
// the end of the step clears it (Hyper-V run 28).
func TestPruneProgress(t *testing.T) {
	a := &Agent{}
	ctx := withRunID(context.Background(), 7)
	a.runStarted(api.Run{ID: 7, Kind: api.KindVMBackup})
	a.progress(ctx, 100, 100, 0)
	step := a.pruneProgress(ctx)
	step(repo.PruneRepack, 1996, 9985)
	p := a.runProgress()
	if len(p) != 1 || p[0].Stage != "prune-repack" || p[0].StageDone != 1996 || p[0].StageTotal != 9985 || p[0].Done != 100 {
		t.Fatalf("progress %+v", p)
	}
	ls := a.local()
	ls.mu.Lock()
	cur := *ls.st.Current
	ls.mu.Unlock()
	if cur.Stage != "prune-repack" || cur.StageDone != 1996 || cur.StageTotal != 9985 || cur.StageSince == nil {
		t.Fatalf("tray status %+v", cur)
	}
	since := *cur.StageSince
	step(repo.PruneRepack, 2000, 9985)
	ls.mu.Lock()
	same := ls.st.Current.StageSince.Equal(since)
	ls.mu.Unlock()
	if !same {
		t.Fatal("the step's start moved within the step")
	}
	a.progressStage(ctx, "", 0, 0)
	if p := a.runProgress(); p[0].Stage != "" {
		t.Fatalf("step not cleared: %+v", p)
	}
	ls.mu.Lock()
	cur = *ls.st.Current
	ls.mu.Unlock()
	if cur.Stage != "" || cur.StageSince != nil {
		t.Fatalf("tray step not cleared: %+v", cur)
	}
}
