package repo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/backend"
)

// copyFixture is an original repository with three backups of random files
// and a copy of them in a second repository (its own key when encrypted).
type copyFixture struct {
	be, cbe *memBackend
	r, c    *Repository
	sns     []*Snapshot
	blobs   [][]ID // data blobs of each backup
}

func newCopyFixture(t *testing.T, pw, cpw string) *copyFixture {
	t.Helper()
	ctx := context.Background()
	f := &copyFixture{be: newMemBackend(), cbe: newMemBackend()}
	var o, co []Option
	if pw != "" {
		o = append(o, Password(pw))
	}
	if cpw != "" {
		co = append(co, Password(cpw))
	}
	f.r = newTestRepo(t, f.be, 2<<20, o...)
	f.c = newTestRepo(t, f.cbe, 2<<20, co...)
	for i := range 3 {
		var ids []ID
		var nodes []Node
		for j, data := range testBlobs("incompressible", 3, 700<<10, uint64(i+1)) {
			id, _, err := f.r.SaveBlob(ctx, DataBlob, data)
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
			nodes = append(nodes, Node{Name: fmt.Sprintf("f%d", j), Type: NodeFile, Content: []ID{id}, Size: uint64(len(data))})
		}
		tree, err := f.r.SaveTree(ctx, &Tree{Nodes: nodes})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.r.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		sn, err := f.r.SaveSnapshot(ctx, &Snapshot{Time: time.Date(2026, 12, 1+i, 3, 0, 0, 0, time.UTC), Hostname: "h", Tree: tree})
		if err != nil {
			t.Fatal(err)
		}
		got, err := f.r.LoadSnapshot(ctx, sn.String())
		if err != nil {
			t.Fatal(err)
		}
		f.sns = append(f.sns, got)
		f.blobs = append(f.blobs, ids)
	}
	if _, _, err := Copy(ctx, f.r, f.c, f.sns, []string{"job:1"}, nil); err != nil {
		t.Fatal(err)
	}
	// Copy saved the copy's index: reopen both so that the indexes are
	// what a later agent run sees.
	f.reopen(t, pw, cpw)
	return f
}

func (f *copyFixture) reopen(t *testing.T, pw, cpw string) {
	t.Helper()
	var err error
	var o, co []Option
	if pw != "" {
		o = append(o, Password(pw))
	}
	if cpw != "" {
		co = append(co, Password(cpw))
	}
	if f.r, err = Open(context.Background(), f.be, o...); err != nil {
		t.Fatal(err)
	}
	if f.c, err = Open(context.Background(), f.cbe, co...); err != nil {
		t.Fatal(err)
	}
	f.r.cfg.PackSize, f.c.cfg.PackSize = 2<<20, 2<<20
}

func packObject(id ID) string { return "data/" + id.String()[:2] + "/" + id.String() }

func (f *copyFixture) packOf(t *testing.T, b ID) ID {
	t.Helper()
	l, ok := f.r.idx.Lookup(BlobHandle{Type: DataBlob, ID: b})
	if !ok {
		t.Fatal("blob not indexed")
	}
	return l.Pack
}

// verify reopens the original and reads every blob every backup needs.
func (f *copyFixture) verify(t *testing.T, pw string) {
	t.Helper()
	ctx := context.Background()
	var o []Option
	if pw != "" {
		o = append(o, Password(pw))
	}
	r, err := Open(ctx, f.be, o...)
	if err != nil {
		t.Fatal(err)
	}
	sns, err := r.ListSnapshots(ctx)
	if err != nil || len(sns) != len(f.sns) {
		t.Fatalf("snapshots %d err %v", len(sns), err)
	}
	used, err := r.BlobsOf(ctx, sns)
	if err != nil {
		t.Fatal(err)
	}
	for h := range used {
		if _, err := r.LoadBlob(ctx, h.Type, h.ID); err != nil {
			t.Fatalf("blob %s: %v", h.ID.Short(), err)
		}
	}
}

func (f *copyFixture) repair(t *testing.T, packs ...ID) (*CopyRepairResult, error) {
	t.Helper()
	ctx := context.Background()
	lock, err := f.r.Lock(ctx, true, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	return f.r.RepairFromCopy(ctx, f.c, packs, nil)
}

func TestRepairFromCopy(t *testing.T) {
	for _, tc := range []struct{ name, pw, cpw string }{
		{"plain", "", ""},
		{"encrypted, other key", "orig-key", "copy-key"},
		{"encrypted original, plain copy", "orig-key", ""},
	} {
		t.Run(tc.name+"/bit flip", func(t *testing.T) {
			f := newCopyFixture(t, tc.pw, tc.cpw)
			pack := f.packOf(t, f.blobs[1][0])
			l, _ := f.r.idx.Lookup(BlobHandle{Type: DataBlob, ID: f.blobs[1][0]})
			f.be.mu.Lock()
			f.be.objs[packObject(pack)][l.Offset+100] ^= 0x40
			f.be.mu.Unlock()
			res, err := f.repair(t, pack)
			if err != nil {
				t.Fatal(err)
			}
			if res.Unrecoverable != 0 || res.Restored == 0 || len(res.Dropped.Snapshots) != 0 {
				t.Fatalf("result %+v dropped %+v", res, res.Dropped)
			}
			f.verify(t, tc.pw)
		})
		t.Run(tc.name+"/missing pack", func(t *testing.T) {
			f := newCopyFixture(t, tc.pw, tc.cpw)
			pack := f.packOf(t, f.blobs[0][0])
			f.be.mu.Lock()
			delete(f.be.objs, packObject(pack))
			f.be.mu.Unlock()
			res, err := f.repair(t, pack)
			if err != nil {
				t.Fatal(err)
			}
			if res.Unrecoverable != 0 || res.Lost == 0 || res.Salvaged != 0 || len(res.Dropped.Snapshots) != 0 {
				t.Fatalf("result %+v dropped %+v", res, res.Dropped)
			}
			f.verify(t, tc.pw)
			// The new index no longer lists the missing pack.
			r2, _ := Open(context.Background(), f.be, optPW(tc.pw)...)
			// An unencrypted repository writes the same bytes again: the pack
			// is healed in place. Otherwise it leaves the index.
			if _, ok := r2.idx.Packs()[pack]; ok != (res.Healed == 1) || (tc.pw == "") != (res.Healed == 1) {
				t.Fatalf("pack in index %v, healed %d", ok, res.Healed)
			}
		})
	}
}

func optPW(pw string) []Option {
	if pw == "" {
		return nil
	}
	return []Option{Password(pw)}
}

// Blobs the copy lacks or holds damaged stay lost; the backups that need
// them are named, the others are repaired.
func TestRepairFromCopyPartial(t *testing.T) {
	f := newCopyFixture(t, "orig-key", "copy-key")
	ctx := context.Background()
	lostA, lostB := f.blobs[0][1], f.blobs[2][2]
	packA, packB := f.packOf(t, lostA), f.packOf(t, f.blobs[2][2])
	packC := f.packOf(t, f.blobs[1][1])
	// The copy lacks lostA entirely (its pack is gone) and holds lostB damaged.
	cl, _ := f.c.idx.Lookup(BlobHandle{Type: DataBlob, ID: lostA})
	cb, _ := f.c.idx.Lookup(BlobHandle{Type: DataBlob, ID: lostB})
	f.cbe.mu.Lock()
	if cl.Pack != cb.Pack {
		delete(f.cbe.objs, packObject(cl.Pack))
	}
	f.cbe.objs[packObject(cb.Pack)][cb.Offset+50] ^= 0x01
	f.cbe.mu.Unlock()
	// All three packs of the original are gone; packC's blobs are fine in the copy.
	f.be.mu.Lock()
	for _, p := range []ID{packA, packB, packC} {
		delete(f.be.objs, packObject(p))
	}
	f.be.mu.Unlock()
	res, err := f.repair(t, packA, packB, packC)
	if err != nil {
		t.Fatal(err)
	}
	if res.Unrecoverable == 0 || len(res.Dropped.Snapshots) == 0 || res.Restored == 0 {
		t.Fatalf("result %+v", res)
	}
	// The repaired repository: no blob of a recovered backup is missing, and
	// the backups reported are exactly those that lack a blob.
	r2, err := Open(ctx, f.be, Password("orig-key"))
	if err != nil {
		t.Fatal(err)
	}
	affected := map[ID]bool{}
	for _, sn := range res.Dropped.Snapshots {
		affected[sn.ID] = true
	}
	sns, _ := r2.ListSnapshots(ctx)
	for _, sn := range sns {
		_, err := r2.BlobsOf(ctx, []*Snapshot{sn})
		if err == nil {
			used, _ := r2.BlobsOf(ctx, []*Snapshot{sn})
			for h := range used {
				if _, lerr := r2.LoadBlob(ctx, h.Type, h.ID); lerr != nil {
					err = lerr
				}
			}
		}
		if (err != nil) != affected[sn.ID] {
			t.Errorf("snapshot %s: read error %v, reported affected %v", sn.ID.Short(), err, affected[sn.ID])
		}
	}
}

// failingLoads makes ranged reads fail (not "not found": a network error)
// after n of them.
type failingLoads struct {
	backend.Backend
	n     atomic.Int64
	after int64
}

func (b *failingLoads) LoadRange(ctx context.Context, name string, off int64, n int) ([]byte, error) {
	if strings.HasPrefix(name, "data/") && b.n.Add(1) > b.after {
		return nil, errors.New("connection reset")
	}
	return b.Backend.LoadRange(ctx, name, off, n)
}

// A read failure in the copy stops the repair before any pack leaves the
// index; running it again finishes the job.
func TestRepairFromCopyInterrupted(t *testing.T) {
	f := newCopyFixture(t, "", "k")
	ctx := context.Background()
	var packs []ID
	for _, b := range [][]ID{f.blobs[0], f.blobs[1]} {
		p := f.packOf(t, b[0])
		packs = append(packs, p)
		f.be.mu.Lock()
		delete(f.be.objs, packObject(p))
		f.be.mu.Unlock()
	}
	flaky := &failingLoads{Backend: f.cbe, after: 0}
	c, err := Open(ctx, flaky, Password("k"))
	if err != nil {
		t.Fatal(err)
	}
	f.c = c
	f.c.cfg.PackSize = 2 << 20
	if _, err := f.repair(t, packs...); err == nil {
		t.Fatal("repair did not stop on the failed read")
	}
	r1, err := Open(ctx, f.be)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range packs {
		if _, ok := r1.idx.Packs()[p]; !ok {
			t.Fatal("a pack left the index although the repair did not finish")
		}
	}
	// Again, with a working copy: the blobs stored by the first attempt count
	// as present, the rest is restored.
	f.reopen(t, "", "k")
	res, err := f.repair(t, packs...)
	if err != nil {
		t.Fatal(err)
	}
	if res.Unrecoverable != 0 || len(res.Dropped.Snapshots) != 0 {
		t.Fatalf("result %+v", res)
	}
	f.verify(t, "")
}

// Cancelling in the middle behaves like a failed read.
func TestRepairFromCopyCancelled(t *testing.T) {
	f := newCopyFixture(t, "", "")
	p := f.packOf(t, f.blobs[0][0])
	f.be.mu.Lock()
	delete(f.be.objs, packObject(p))
	f.be.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	lock, _ := f.r.Lock(context.Background(), true, time.Second)
	_, err := f.r.RepairFromCopy(ctx, f.c, []ID{p}, nil)
	lock.Unlock()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	r1, _ := Open(context.Background(), f.be)
	if _, ok := r1.idx.Packs()[p]; !ok {
		t.Fatal("pack left the index")
	}
	if _, err := f.repair(t, p); err != nil {
		t.Fatal(err)
	}
	f.verify(t, "")
}
