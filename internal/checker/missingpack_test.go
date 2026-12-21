package checker_test

import (
	"bytes"
	"context"
	"errors"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/checker"
	"github.com/max-zit/backupzit/internal/repo"
)

var errPackLost = errors.New("pack upload lost")

// lossyBackend keeps objects in memory. Armed, the next pack upload fails
// and its bytes are remembered: every later save of those bytes fails too,
// so that pack is lost for good. Counts only names below data/.
type lossyBackend struct {
	mu   sync.Mutex
	objs map[string][]byte
	arm  bool
	lost []byte
}

func (b *lossyBackend) Save(_ context.Context, name string, data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.objs == nil {
		b.objs = map[string][]byte{}
	}
	if strings.HasPrefix(name, "data/") {
		if b.lost != nil && bytes.Equal(b.lost, data) {
			return errPackLost
		}
		if b.arm {
			b.arm = false
			b.lost = append([]byte(nil), data...)
			return errPackLost
		}
	}
	b.objs[name] = append([]byte(nil), data...)
	return nil
}

func (b *lossyBackend) Load(_ context.Context, name string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.objs[name]
	if !ok {
		return nil, backend.ErrNotFound
	}
	return append([]byte(nil), v...), nil
}

func (b *lossyBackend) LoadRange(ctx context.Context, name string, off int64, n int) ([]byte, error) {
	v, err := b.Load(ctx, name)
	if err != nil {
		return nil, err
	}
	if off < 0 {
		off += int64(len(v))
	}
	if off < 0 || off+int64(n) > int64(len(v)) {
		return nil, errors.New("range out of bounds")
	}
	return v[off : off+int64(n)], nil
}

func (b *lossyBackend) Size(_ context.Context, name string) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.objs[name]
	if !ok {
		return 0, backend.ErrNotFound
	}
	return int64(len(v)), nil
}

func (b *lossyBackend) List(_ context.Context, dir string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for n := range b.objs {
		if strings.HasPrefix(n, dir+"/") {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (b *lossyBackend) Remove(_ context.Context, name string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.objs, name)
	return nil
}

func (b *lossyBackend) Location() string { return "memory" }
func (b *lossyBackend) Close() error     { return nil }

func randomBytes(n int, seed int64) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(seed)).Read(b)
	return b
}

// I8: after a run lost a pack, the flow drops the guest whose blobs were in
// it and its orphaned image. A reopened repository (its index holds only
// the good packs) is clean for the data check; without the image drop the
// orphan's block map points at the lost pack and the check reports missing
// blobs.
func TestMissingPackAfterLoss(t *testing.T) {
	ctx := context.Background()
	be := &lossyBackend{arm: true}
	r, err := repo.Init(ctx, be)
	if err != nil {
		t.Fatal(err)
	}

	// Guest A: three 6 MiB blobs and their block map fill the 16 MiB pack.
	// Its upload and every rescue fail: the pack is lost for good.
	gA := r.BeginGuest()
	a0, _, err := r.SaveBlob(ctx, repo.DataBlob, randomBytes(6<<20, 1))
	if err != nil {
		t.Fatal(err)
	}
	a1, _, err := r.SaveBlob(ctx, repo.DataBlob, randomBytes(6<<20, 2))
	if err != nil {
		t.Fatal(err)
	}
	mapA, err := r.SaveBlockMap(ctx, []repo.ID{a0, a1})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.SaveBlob(ctx, repo.DataBlob, randomBytes(6<<20, 3)); err != nil {
		t.Fatal(err)
	}
	if err := r.GuestDone(ctx); !errors.Is(err, repo.ErrIncomplete) {
		t.Fatalf("GuestDone for the lost guest: %v, want ErrIncomplete", err)
	}

	// Guest B afterwards: its pack succeeds, so its image stays valid.
	gB := r.BeginGuest()
	b, _, err := r.SaveBlob(ctx, repo.DataBlob, randomBytes(1<<20, 4))
	if err != nil {
		t.Fatal(err)
	}
	headB, _, err := r.SaveBlob(ctx, repo.DataBlob, []byte("head of guest B"))
	if err != nil {
		t.Fatal(err)
	}
	mapB, err := r.SaveBlockMap(ctx, []repo.ID{b})
	if err != nil {
		t.Fatal(err)
	}
	tree, err := r.SaveTree(ctx, &repo.Tree{})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.GuestDone(ctx); err != nil {
		t.Fatalf("GuestDone for the other guest: %v, want nil", err)
	}
	if err := r.Flush(ctx); !errors.Is(err, repo.ErrIncomplete) {
		t.Fatalf("Flush after the loss: %v, want ErrIncomplete", err)
	}

	// The flow's snapshot: guest A is dropped from Guests and Stats.Failed
	// names it; its image is still in Images until the hygiene call.
	imgA := repo.DiskImage{Number: 0, Head: a0, Partitions: []repo.PartitionImage{{Number: 1, Included: true, BlockSize: 4096, Blocks: 2, Maps: mapA}}}
	imgB := repo.DiskImage{Number: 0, Head: headB, Partitions: []repo.PartitionImage{{Number: 1, Included: true, BlockSize: 4096, Blocks: 1, Maps: mapB}}}
	sn := &repo.Snapshot{
		Time:     time.Now().UTC(),
		Hostname: "checker-test",
		Tree:     tree,
		Paths:    []string{"test/2"},
		Guests:   []repo.Guest{{Platform: "test", Type: "vm", VMID: 2, Name: "guest B", Disks: []repo.GuestDisk{{Key: "disk0", Image: 1}}}},
		Images:   []repo.DiskImage{imgA, imgB},
		Stats:    repo.SnapshotStats{Failed: []string{"guest A"}},
	}
	if n := sn.DropUnreferencedImages(); n != 1 {
		t.Fatalf("dropped %d images, want 1", n)
	}
	if len(sn.Images) != 1 || sn.Images[0].Head != headB {
		t.Fatalf("remaining images: %+v", sn.Images)
	}
	if got := sn.Guests[0].Disks[0].Image; got != 0 || got >= len(sn.Images) {
		t.Fatalf("guest B disk points at image %d of %d", got, len(sn.Images))
	}
	_ = gA
	_ = gB

	// A reopened repository loads only the index files the incomplete Flush
	// wrote (the lost pack was never indexed): its Flush is green.
	_ = r.Close()
	r2, err := repo.Open(ctx, be)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	if err := r2.Flush(ctx); err != nil {
		t.Fatalf("Flush after reopen: %v", err)
	}
	if _, err := r2.SaveSnapshot(ctx, sn); err != nil {
		t.Fatalf("save snapshot: %v", err)
	}

	res, err := checker.Run(ctx, r2, checker.Options{ReadData: true, RetryPause: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK() || len(res.Damaged) != 0 {
		t.Fatalf("data check after the loss: errors %v, damaged %v", res.Errors, res.Damaged)
	}
}
