package repo

import (
	"context"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/backend"
)

// slowLocal is a local folder whose uploads take a while, as on a slow
// line: packs queue for their upload slot.
type slowLocal struct {
	*backend.Local
	delay time.Duration
}

func (s *slowLocal) Save(ctx context.Context, name string, data []byte) error {
	time.Sleep(s.delay)
	return s.Local.Save(ctx, name, data)
}

// peakHeap samples the Go heap while fn runs.
func peakHeap(fn func()) (peakInuse, peakSys uint64) {
	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		var ms runtime.MemStats
		for !stop.Load() {
			runtime.ReadMemStats(&ms)
			peakInuse = max(peakInuse, ms.HeapInuse)
			peakSys = max(peakSys, ms.Sys)
			time.Sleep(20 * time.Millisecond)
		}
	}()
	fn()
	stop.Store(true)
	wg.Wait()
	return peakInuse, peakSys
}

// TestPruneMemory measures the memory of a prune that repacks 16 MiB packs
// of 1 MiB blocks (as Hyper-V backups store them) with 8 uploads at once.
// BACKUPZIT_PRUNE_SIM=1 go test ./internal/repo -run PruneMemory -v
func TestPruneMemory(t *testing.T) {
	if os.Getenv("BACKUPZIT_PRUNE_SIM") == "" {
		t.Skip("measurement; set BACKUPZIT_PRUNE_SIM=1")
	}
	ctx := context.Background()
	loc, err := backend.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	be := &slowLocal{Local: loc}
	r := newTestRepo(t, be, DefaultPackSize)
	r.maxUploads, r.uploads = 8, 8
	// 3,000 blocks of 1 MiB, half compressible; every other block unused.
	half := make([]byte, 1<<20)
	var used []ID
	for i := 0; i < 3000; i++ {
		b := append([]byte(nil), half...)
		copy(b, randBlob(int64(i), 512<<10))
		id, _, err := r.SaveBlob(ctx, DataBlob, b)
		if err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			used = append(used, id)
		}
	}
	tree, err := r.SaveTree(ctx, &Tree{Nodes: []Node{{Name: "disk", Type: NodeFile, Content: used}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SaveSnapshot(ctx, &Snapshot{Time: time.Now(), Tree: tree}); err != nil {
		t.Fatal(err)
	}
	r2, err := Open(ctx, be)
	if err != nil {
		t.Fatal(err)
	}
	r2.maxUploads, r2.uploads = 8, 8
	be.delay = 300 * time.Millisecond
	runtime.GC()
	var st *PruneStats
	inuse, sys := peakHeap(func() {
		st, err = r2.Prune(ctx, AutoPrune(PruneOptions{}))
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("repacked %d packs: peak heap in use %d MiB, from the OS %d MiB", st.PacksRepacked, inuse>>20, sys>>20)
}

// TestPruneMemoryPerBlock measures what the tables of a prune cost per
// block of the repository (no repacking): many small blocks.
func TestPruneMemoryPerBlock(t *testing.T) {
	if os.Getenv("BACKUPZIT_PRUNE_SIM") == "" {
		t.Skip("measurement; set BACKUPZIT_PRUNE_SIM=1")
	}
	ctx := context.Background()
	loc, err := backend.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := newTestRepo(t, loc, DefaultPackSize)
	const n = 400000
	var ids []ID
	for i := 0; i < n; i++ {
		id, _, err := r.SaveBlob(ctx, DataBlob, randBlob(int64(i), 64))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	tree, err := r.SaveTree(ctx, &Tree{Nodes: []Node{{Name: "disk", Type: NodeFile, Content: ids[:n-1000]}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SaveSnapshot(ctx, &Snapshot{Time: time.Now(), Tree: tree}); err != nil {
		t.Fatal(err)
	}
	ids = nil
	r2, err := Open(ctx, loc)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	before := ms.HeapInuse
	inuse, _ := peakHeap(func() {
		_, err = r2.Prune(ctx, PruneOptions{NoRepack: true})
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d blocks: heap %d MiB with the index loaded, peak %d MiB in the prune: %d bytes a block more", n, before>>20, inuse>>20, (inuse-before)/n)
}
