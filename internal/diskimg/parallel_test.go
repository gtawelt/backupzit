package diskimg

import (
	"bytes"
	"context"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
)

// slowDisk answers each read after a delay, like a disk that has to seek,
// and counts the reads running at once.
type slowDisk struct {
	b     []byte
	delay time.Duration

	mu          sync.Mutex
	active, top int
	reads       int
}

func (d *slowDisk) ReadAt(p []byte, off int64) (int, error) {
	d.mu.Lock()
	d.active++
	d.top = max(d.top, d.active)
	d.reads++
	d.mu.Unlock()
	if d.delay > 0 {
		time.Sleep(d.delay)
	}
	n := copy(p, d.b[off:])
	d.mu.Lock()
	d.active--
	d.mu.Unlock()
	return n, nil
}

// scatteredAreas are n changes of 16 KiB (the granularity of Hyper-V's
// change tracking) spread over a disk, as changed block tracking reports
// them for a file server, plus one long area (a new large file).
func scatteredAreas(size uint64, n int, seed int64) []Area {
	rng := rand.New(rand.NewSource(seed))
	areas := []Area{{Offset: size / 2, Length: 10 * BlockSize}}
	for range n {
		areas = append(areas, Area{Offset: uint64(rng.Int63n(int64(size-16<<10))) &^ (16<<10 - 1), Length: 16 << 10})
	}
	return areas
}

// packNames lists the packs of a repository: a pack is named by the hash
// of its bytes, so equal names are byte-identical packs.
func packNames(t testing.TB, r *repo.Repository) []string {
	t.Helper()
	names, err := r.Backend().List(context.Background(), "data")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(names)
	return names
}

// Reading with several readers must not change what is stored: the same
// block map, the same blobs in the same packs in the same order, whatever
// the number of readers (deduplication against older backups depends on
// it).
func TestReadersDoNotChangeTheBackup(t *testing.T) {
	ctx := context.Background()
	const size = 120 * BlockSize
	base := make([]byte, size)
	rand.New(rand.NewSource(11)).Read(base)
	clear(base[20*BlockSize : 60*BlockSize]) // unallocated space
	changed := append([]byte(nil), base...)
	areas := scatteredAreas(size, 40, 12)
	rng := rand.New(rand.NewSource(13))
	for _, a := range areas {
		rng.Read(changed[a.Offset : a.Offset+a.Length])
	}
	type result struct {
		img   repo.DiskImage
		ids   []repo.ID
		packs []string
		stats repo.WriteStats
	}
	run := func(readers int) result {
		r := testRepo(t)
		full, err := StoreAreasOpt(ctx, r, &slowDisk{b: base}, size, []Area{{0, size}}, nil, 0, "d", "test", Options{Readers: readers})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Flush(ctx); err != nil { // only blocks in the index are reused
			t.Fatal(err)
		}
		var planned, progressed uint64
		var tm Timing
		img, err := StoreAreasOpt(ctx, r, &slowDisk{b: changed}, size, areas, &full, 0, "d", "test", Options{Readers: readers,
			Planned: func(n uint64) { planned = n }, Progress: func(n uint64) { progressed += n }, Timing: &tm})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		if planned == 0 || planned >= size || planned != progressed || tm.Bytes != planned {
			t.Errorf("%d readers: planned %d, progress %d, timing %d bytes of a %d byte disk", readers, planned, progressed, tm.Bytes, size)
		}
		if tm.Readers != min(readers, tm.Runs) || tm.Runs < 20 || tm.Total <= 0 {
			t.Errorf("%d readers: timing %+v", readers, tm)
		}
		ids, err := r.LoadBlockMap(ctx, &img.Partitions[0])
		if err != nil {
			t.Fatal(err)
		}
		out := &memDisk{b: make([]byte, size)}
		if err := Write(ctx, r, &img, out, true, nil); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(out.b, changed) {
			t.Errorf("%d readers: the restored disk differs", readers)
		}
		st := r.Stats()
		st.UploadBusy, st.UploadWait, st.Compress = 0, 0, 0
		return result{img, ids, packNames(t, r), st}
	}
	want := run(1)
	for _, readers := range []int{2, 8, 32} {
		if testing.Short() && readers == 2 {
			continue
		}
		got := run(readers)
		if !reflect.DeepEqual(got.img, want.img) {
			t.Errorf("%d readers: image %+v, with one reader %+v", readers, got.img, want.img)
		}
		if !reflect.DeepEqual(got.ids, want.ids) {
			t.Errorf("%d readers: the block map differs", readers)
		}
		if !reflect.DeepEqual(got.packs, want.packs) {
			t.Errorf("%d readers: packs %v, with one reader %v", readers, got.packs, want.packs)
		}
		if got.stats != want.stats {
			t.Errorf("%d readers: statistics %+v, with one reader %+v", readers, got.stats, want.stats)
		}
	}
}

// Scattered changes are read several at once, never more than Readers, and
// StoreAreas keeps reading one run ahead as before.
func TestReadersOverlap(t *testing.T) {
	ctx := context.Background()
	const size = 400 * BlockSize
	b := make([]byte, size) // zeros: nothing to hash or store, so reading is all the time
	var areas []Area
	for i := uint64(0); i < 400; i += 4 { // 100 runs of one block
		areas = append(areas, Area{Offset: i * BlockSize, Length: 16 << 10})
	}
	elapsed := map[int]time.Duration{}
	for _, readers := range []int{1, 8} {
		disk := &slowDisk{b: b, delay: 20 * time.Millisecond}
		var tm Timing
		start := time.Now()
		if _, err := StoreAreasOpt(ctx, testRepo(t), disk, size, areas, nil, 0, "d", "test", Options{Readers: readers, Timing: &tm}); err != nil {
			t.Fatal(err)
		}
		elapsed[readers] = time.Since(start)
		if disk.top > readers || (readers > 1 && disk.top < 2) {
			t.Errorf("%d readers: %d reads at once", readers, disk.top)
		}
		if disk.active != 0 {
			t.Errorf("%d readers: %d reads still running", readers, disk.active)
		}
		if tm.Runs != disk.reads || tm.Read < time.Duration(disk.reads)*disk.delay {
			t.Errorf("%d readers: timing %+v for %d reads of %v", readers, tm, disk.reads, disk.delay)
		}
	}
	// 100 reads of 20 ms take at least two seconds one after another and a
	// quarter of a second eight at once; half is far from both.
	if elapsed[8] > elapsed[1]/2 {
		t.Errorf("8 readers took %v, one reader %v: reads did not overlap", elapsed[8], elapsed[1])
	}
	disk := &slowDisk{b: b}
	if _, err := StoreAreas(ctx, testRepo(t), disk, size, areas, nil, 0, "d", "test", nil); err != nil {
		t.Fatal(err)
	}
	if disk.top != 1 {
		t.Errorf("StoreAreas: %d reads at once, want 1", disk.top)
	}
}

// A cancelled backup with several readers ends with the context's error
// and leaves no read running.
func TestReadersCancel(t *testing.T) {
	const size = 200 * BlockSize
	b := make([]byte, size)
	rand.New(rand.NewSource(31)).Read(b)
	var areas []Area
	for i := uint64(0); i < 200; i += 2 {
		areas = append(areas, Area{Offset: i * BlockSize, Length: 16 << 10})
	}
	ctx, cancel := context.WithCancel(context.Background())
	disk := &slowDisk{b: b, delay: 2 * time.Millisecond}
	n := 0
	_, err := StoreAreasOpt(ctx, testRepo(t), disk, size, areas, nil, 0, "d", "test", Options{Readers: 8, Progress: func(uint64) {
		if n++; n == 10 {
			cancel()
		}
	}})
	if err != context.Canceled {
		t.Fatalf("error %v, want context.Canceled", err)
	}
	if disk.active != 0 {
		t.Errorf("%d reads still running", disk.active)
	}
}

// BenchmarkScatteredChanges is an incremental backup of 400 changed blocks
// spread over a disk whose every read takes 4 ms (a hard disk array that
// seeks), with one read at a time as before and with the default: MB/s of
// data read.
func BenchmarkScatteredChanges(b *testing.B) {
	const size = 2048 * BlockSize
	data := make([]byte, size)
	rand.New(rand.NewSource(41)).Read(data)
	var areas []Area
	for i := uint64(0); i < 2000; i += 5 {
		areas = append(areas, Area{Offset: i * BlockSize, Length: 16 << 10})
	}
	for _, bc := range []struct {
		name    string
		readers int
	}{{"readers=1", 1}, {"readers=4", 4}, {"readers=8", 8}, {"readers=16", 16}} {
		b.Run(bc.name, func(b *testing.B) {
			b.SetBytes(int64(len(areas)) * BlockSize)
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				be, err := backend.OpenLocal(b.TempDir())
				if err != nil {
					b.Fatal(err)
				}
				r, err := repo.Init(context.Background(), be)
				if err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
				if _, err := StoreAreasOpt(context.Background(), r, &slowDisk{b: data, delay: 4 * time.Millisecond}, size, areas, nil, 0, "bench", "bench", Options{Readers: bc.readers}); err != nil {
					b.Fatal(err)
				}
				if err := r.Flush(context.Background()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// oneAtATime is a handle that, like a synchronous Windows handle, must not
// be used by two reads at once.
type oneAtATime struct {
	b    []byte
	busy sync.Mutex
	t    *testing.T
}

func (h *oneAtATime) ReadAt(p []byte, off int64) (int, error) {
	if !h.busy.TryLock() {
		h.t.Error("two reads at once on one handle")
		return 0, nil
	}
	defer h.busy.Unlock()
	time.Sleep(time.Millisecond)
	return copy(p, h.b[off:]), nil
}

// A ReaderPool gives every read a handle of its own, so a disk opened
// several times is read in several places at once.
func TestReaderPool(t *testing.T) {
	const size = 64 * BlockSize
	b := make([]byte, size)
	rand.New(rand.NewSource(51)).Read(b)
	var areas []Area
	for i := uint64(0); i < 64; i += 2 {
		areas = append(areas, Area{Offset: i * BlockSize, Length: 16 << 10})
	}
	pool := NewReaderPool(&oneAtATime{b: b, t: t}, &oneAtATime{b: b, t: t}, &oneAtATime{b: b, t: t})
	r := testRepo(t)
	img, err := StoreAreasOpt(context.Background(), r, pool, size, areas, nil, 0, "d", "test", Options{Readers: 8})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	out := &memDisk{b: make([]byte, size)}
	if err := Write(context.Background(), r, &img, out, true, nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 64; i++ {
		want := b[i*BlockSize : (i+1)*BlockSize]
		if i%2 == 1 { // not in an area: never read, so empty
			want = make([]byte, BlockSize)
		}
		if !bytes.Equal(out.b[i*BlockSize:(i+1)*BlockSize], want) {
			t.Fatalf("block %d differs", i)
		}
	}
}

// A job that changes its VM block size reads the whole disk once and says
// why: the log said "incremental" while a 200 GiB disk was read and
// uploaded in full.
func TestFallbackBlockSizeChanged(t *testing.T) {
	ctx := context.Background()
	const size = 8 * BlockSize
	b := make([]byte, size)
	rand.New(rand.NewSource(61)).Read(b)
	r := testRepo(t)
	full, err := StoreAreasOpt(ctx, r, &slowDisk{b: b}, size, []Area{{0, size}}, nil, 0, "d", "test", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	var reasons []string
	var planned uint64
	opt := Options{Fallback: func(reason string) { reasons = append(reasons, reason) }, Planned: func(n uint64) { planned = n }}
	if _, err := StoreAreasOpt(ctx, r, &slowDisk{b: b}, size, []Area{{0, 16 << 10}}, &full, 0, "d", "test", opt); err != nil {
		t.Fatal(err)
	}
	if len(reasons) != 0 || planned != BlockSize {
		t.Fatalf("same block size: %v, %d bytes planned", reasons, planned)
	}
	if err := r.SetVMBlockSizeKiB(256); err != nil {
		t.Fatal(err)
	}
	if _, err := StoreAreasOpt(ctx, r, &slowDisk{b: b}, size, []Area{{0, 16 << 10}}, &full, 0, "d", "test", opt); err != nil {
		t.Fatal(err)
	}
	if strings.Join(reasons, ",") != "block_size_changed" || planned != size {
		t.Fatalf("block size changed: %v, %d bytes planned", reasons, planned)
	}
}
