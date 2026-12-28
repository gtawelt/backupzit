package repo

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// byteCountBackend counts the bytes of data packs written and read.
type byteCountBackend struct {
	*memBackend
	mu            sync.Mutex
	saved, loaded uint64
}

func (c *byteCountBackend) Save(ctx context.Context, name string, data []byte) error {
	if strings.HasPrefix(name, "data/") {
		c.mu.Lock()
		c.saved += uint64(len(data))
		c.mu.Unlock()
	}
	return c.memBackend.Save(ctx, name, data)
}

func (c *byteCountBackend) LoadRange(ctx context.Context, name string, off int64, n int) ([]byte, error) {
	if strings.HasPrefix(name, "data/") {
		c.mu.Lock()
		c.loaded += uint64(n)
		c.mu.Unlock()
	}
	return c.memBackend.LoadRange(ctx, name, off, n)
}

func (c *byteCountBackend) reset() (saved, loaded uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	saved, loaded = c.saved, c.loaded
	c.saved, c.loaded = 0, 0
	return saved, loaded
}

func (c *byteCountBackend) dataBytes() (n uint64) {
	for _, b := range c.objects("data/") {
		n += uint64(len(b))
	}
	return n
}

// diskSim is a VM disk of fixed blocks backed up with retention 1: every run
// changes some blocks, stores a new backup, removes the previous one and
// prunes, as the agent does after a Hyper-V backup.
type diskSim struct {
	t       testing.TB
	be      *byteCountBackend
	blocks  []int // version of each block
	blockSz int
	rnd     *rand.Rand
	prev    ID
}

func newDiskSim(t testing.TB, blocks, blockSz int) *diskSim {
	return &diskSim{t: t, be: &byteCountBackend{memBackend: newMemBackend()}, blocks: make([]int, blocks), blockSz: blockSz, rnd: rand.New(rand.NewSource(1))}
}

func (d *diskSim) content(i int) []byte {
	return randBlob(int64(i)<<20|int64(d.blocks[i]), d.blockSz)
}

// run changes the share change of the blocks (scattered), backs up, removes
// the previous backup and prunes with opts; it returns the prune's stats
// and the pack bytes it wrote and read.
func (d *diskSim) run(r *Repository, change float64, opts PruneOptions) (*PruneStats, uint64, uint64) {
	d.t.Helper()
	ctx := context.Background()
	for i := range d.blocks {
		if d.rnd.Float64() < change {
			d.blocks[i]++
		}
	}
	ids := make([]ID, len(d.blocks))
	for i := range d.blocks {
		id, _, err := r.SaveBlob(ctx, DataBlob, d.content(i))
		if err != nil {
			d.t.Fatal(err)
		}
		ids[i] = id
	}
	tree, err := r.SaveTree(ctx, &Tree{Nodes: []Node{{Name: "disk", Type: NodeFile, Content: ids}}})
	if err != nil {
		d.t.Fatal(err)
	}
	if err := r.Flush(ctx); err != nil {
		d.t.Fatal(err)
	}
	sn, err := r.SaveSnapshot(ctx, &Snapshot{Time: time.Now(), Tree: tree})
	if err != nil {
		d.t.Fatal(err)
	}
	if !d.prev.IsNull() {
		if err := r.RemoveSnapshot(ctx, d.prev); err != nil {
			d.t.Fatal(err)
		}
	}
	d.prev = sn
	d.be.reset()
	st, err := r.Prune(ctx, opts)
	if err != nil {
		d.t.Fatal(err)
	}
	saved, loaded := d.be.reset()
	return st, saved, loaded
}

// verify reads every block of the newest backup back.
func (d *diskSim) verify(r *Repository) {
	d.t.Helper()
	ctx := context.Background()
	sn, err := r.LoadSnapshot(ctx, d.prev.String())
	if err != nil {
		d.t.Fatal(err)
	}
	tree, err := r.LoadTree(ctx, sn.Tree)
	if err != nil {
		d.t.Fatal(err)
	}
	for i, id := range tree.Nodes[0].Content {
		b, err := r.LoadBlob(ctx, DataBlob, id)
		if err != nil {
			d.t.Fatalf("block %d: %v", i, err)
		}
		if !bytes.Equal(b, d.content(i)) {
			d.t.Fatalf("block %d differs", i)
		}
	}
}

// fakeClock advances by step every time prune asks it for the time.
func fakeClock(t *testing.T, step time.Duration) {
	now := time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	pruneNow = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(step)
		return now
	}
	t.Cleanup(func() { pruneNow = time.Now })
}

// RepackFor stops the repacking when its time is over: the packs left stay
// as they are, the data stays readable, and the next prune goes on with
// them. Steps report reading, repacking (packs done of total) and deleting.
func TestPruneRepackForStopsEarly(t *testing.T) {
	fakeClock(t, time.Minute)
	d := newDiskSim(t, 1024, 4<<10)
	r := newTestRepo(t, d.be, 64<<10)
	r.maxUploads = 1
	var steps []string
	opts := PruneOptions{RepackFor: 3 * time.Minute, Step: func(s string, done, total int) {
		steps = append(steps, fmt.Sprintf("%s %d/%d", s, done, total))
	}}
	d.run(r, 0, opts)
	st, _, _ := d.run(r, 0.4, opts)
	d.verify(r)
	if st.PacksRepacked == 0 || st.PacksPartlyUsed == 0 || st.BytesUnusedKept == 0 || st.PacksSkipped != 0 {
		t.Fatalf("stats: %+v", st)
	}
	total := st.PacksRepacked + st.PacksPartlyUsed
	if st.PacksRepacked > 4 {
		t.Fatalf("repacked %d of %d packs in 3 minutes of one minute each", st.PacksRepacked, total)
	}
	var sawRepack, sawDelete bool
	for _, s := range steps {
		sawRepack = sawRepack || s == fmt.Sprintf("repack %d/%d", st.PacksRepacked, total)
		sawDelete = sawDelete || strings.HasPrefix(s, "delete ")
	}
	if steps[0] != "read 0/0" || !sawRepack || !sawDelete {
		t.Fatalf("steps: %v", steps)
	}
	// Without a bound the next prune repacks what waited.
	st2, err := r.Prune(context.Background(), PruneOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if st2.PacksRepacked < st.PacksPartlyUsed {
		t.Fatalf("the next prune repacked %d packs, %d waited", st2.PacksRepacked, st.PacksPartlyUsed)
	}
	d.verify(r)
}

// The packs with the largest unused share are repacked first.
func TestPruneRepacksMostUnusedFirst(t *testing.T) {
	ctx := context.Background()
	mem := newMemBackend()
	r := newTestRepo(t, mem, 64<<10)
	r.maxUploads = 1
	// Four packs of 8 blobs each; the backup uses 6, 4, 2 and 5 of them.
	usedOf := []int{6, 4, 2, 5}
	var used []ID
	packOf := map[ID]int{}
	for p, n := range usedOf {
		for i := 0; i < 8; i++ {
			id, _, err := r.SaveBlob(ctx, DataBlob, randBlob(int64(p*100+i), 8<<10))
			if err != nil {
				t.Fatal(err)
			}
			packOf[id] = p
			if i < n {
				used = append(used, id)
			}
		}
		if err := r.Flush(ctx); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := r.SaveTree(ctx, &Tree{Nodes: []Node{{Name: "f", Type: NodeFile, Content: used}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SaveSnapshot(ctx, &Snapshot{Time: time.Now(), Tree: tree}); err != nil {
		t.Fatal(err)
	}
	before := map[int]ID{}
	for id, p := range packOf {
		l, _ := r.idx.Lookup(BlobHandle{Type: DataBlob, ID: id})
		before[p] = l.Pack
	}
	fakeClock(t, time.Minute)
	st, err := r.Prune(ctx, PruneOptions{RepackFor: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	// Over 0.3 unused: packs 1 (4/8), 2 (6/8) and 3 (3/8); pack 2 first.
	if st.PacksRepacked != 1 || st.PacksPartlyUsed != 2 {
		t.Fatalf("stats: %+v", st)
	}
	left := dataPacks(mem)
	for p, id := range before {
		gone := !left[packName(id)]
		if gone != (p == 2) {
			t.Fatalf("pack %d gone: %v", p, gone)
		}
	}
}

// AutoPrune repacks from half unused and for at most 30 minutes.
func TestAutoPrune(t *testing.T) {
	o := AutoPrune(PruneOptions{DryRun: true})
	if o.RepackUnusedRatio != 0.5 || o.RepackFor != 30*time.Minute || !o.DryRun {
		t.Fatalf("%+v", o)
	}
}

// TestPruneRepackCost measures what a VM backup with retention 1 costs the
// prune after each run: pack bytes written (the upload) and read, with
// the threshold of a manual prune (0.3) and higher ones (AutoPrune: 0.5). Run with
// BACKUPZIT_PRUNE_SIM=1 go test ./internal/repo -run PruneRepackCost -v
func TestPruneRepackCost(t *testing.T) {
	if os.Getenv("BACKUPZIT_PRUNE_SIM") == "" {
		t.Skip("measurement; set BACKUPZIT_PRUNE_SIM=1")
	}
	const runs, blocks, blockSz, packSz = 30, 8192, 8 << 10, 256 << 10
	for _, change := range []float64{0.02, 0.08, 0.2} {
		for _, ratio := range []float64{0.3, 0.5, 0.7} {
			d := newDiskSim(t, blocks, blockSz)
			r := newTestRepo(t, d.be, packSz)
			var saved, loaded uint64
			var packs int
			start := time.Now()
			for run := 0; run < runs; run++ {
				st, s, l := d.run(r, change, PruneOptions{RepackUnusedRatio: ratio})
				if run == 0 {
					continue // the first backup frees nothing
				}
				saved += s
				loaded += l
				packs += st.PacksRepacked
			}
			d.verify(r)
			disk := uint64(blocks * blockSz)
			t.Logf("change %4.0f%%/run, repack from %3.0f%% unused: repacked %6d packs, upload %6.1f%% of the disk per run, download %6.1f%%, repository %5.1f%% of the disk, %s",
				change*100, ratio*100, packs,
				100*float64(saved)/float64(disk)/float64(runs-1),
				100*float64(loaded)/float64(disk)/float64(runs-1),
				100*float64(d.be.dataBytes())/float64(disk), time.Since(start).Round(time.Millisecond))
		}
	}
}
