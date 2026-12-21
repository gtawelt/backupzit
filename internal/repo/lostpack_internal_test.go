package repo

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
)

func lostPackOf(t *testing.T, r *Repository) lostPack {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lostPacks) == 0 {
		t.Fatal("no lost pack recorded")
	}
	return r.lostPacks[0]
}

// markerBackend fails every pack upload whose bytes contain the marker: the
// middle pack of three can fail for good while its neighbours succeed.
type markerBackend struct {
	*memBackend
	mu     sync.Mutex
	marker []byte
}

func (m *markerBackend) setMarker(b []byte) {
	m.mu.Lock()
	m.marker = b
	m.mu.Unlock()
}

func (m *markerBackend) Save(ctx context.Context, name string, data []byte) error {
	m.mu.Lock()
	mark := m.marker
	m.mu.Unlock()
	if mark != nil && bytes.Contains(data, mark) {
		return errUpload
	}
	return m.memBackend.Save(ctx, name, data)
}

// I1: after a lost pack none of its blobs is pending any more, the upload
// error is not sticky and the run ends incomplete.
func TestLostPackReleasesBlobs(t *testing.T) {
	ctx := context.Background()
	be := newMemBackend()
	r := newTestRepo(t, be, 1<<20)
	data := testBlobs("incompressible", 1, 1<<20, 1)[0]
	be.failPacks = be.packs + 1 // the upload and every rescue fail for good
	if _, _, err := r.SaveBlob(ctx, DataBlob, data); err != nil {
		t.Fatal(err)
	}
	r.waitUploads()
	_ = lostPackOf(t, r)
	r.mu.Lock()
	_, pending := r.pending[BlobHandle{Type: DataBlob, ID: Hash(data)}]
	r.mu.Unlock()
	if pending {
		t.Error("a blob of the lost pack is still pending")
	}
	if err := r.UploadErr(); err != nil {
		t.Errorf("UploadErr after a lost pack: %v, want nil", err)
	}
	if err := r.Flush(ctx); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("Flush after a lost pack: %v, want ErrIncomplete", err)
	}
}

// I4: Flush returns an error matching ErrIncomplete, naming the count and
// the short IDs of the missing packs; the upload error stays reachable.
func TestLostPackRunIsIncomplete(t *testing.T) {
	ctx := context.Background()
	be := newMemBackend()
	r := newTestRepo(t, be, 1<<20)
	data := testBlobs("incompressible", 1, 1<<20, 2)[0]
	be.failPacks = be.packs + 1
	if _, _, err := r.SaveBlob(ctx, DataBlob, data); err != nil {
		t.Fatal(err)
	}
	err := r.Flush(ctx)
	if !errors.Is(err, ErrIncomplete) {
		t.Fatalf("Flush: %v, want ErrIncomplete", err)
	}
	if !errors.Is(err, errUpload) {
		t.Errorf("Flush: %v does not match the upload error", err)
	}
	lp := lostPackOf(t, r)
	if !strings.Contains(err.Error(), "run incomplete: 1 pack(s) missing:") || !strings.Contains(err.Error(), lp.id.Short()) {
		t.Errorf("error text %q does not name one pack and %s", err, lp.id.Short())
	}
}

// I5: after a loss the same bytes count as new again and the next Flush is
// green.
func TestLostPackLaterSaveWorks(t *testing.T) {
	ctx := context.Background()
	be := newMemBackend()
	r := newTestRepo(t, be, 1<<20)
	data := testBlobs("incompressible", 1, 1<<20, 3)[0]
	be.failPacks = be.packs + 1
	if _, _, err := r.SaveBlob(ctx, DataBlob, data); err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(ctx); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("first Flush: %v, want ErrIncomplete", err)
	}
	be.failPacks = 0 // the storage works again
	if _, added, err := r.SaveBlob(ctx, DataBlob, data); err != nil || !added {
		t.Fatalf("save after the loss: added %v, err %v; want added true", added, err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatalf("second Flush: %v, want nil", err)
	}
	got, err := r.LoadBlob(ctx, DataBlob, Hash(data))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("load after the second save: %d bytes, %v", len(got), err)
	}
}

// I7/I2: a pack whose upload fails once is rescued immediately on the short
// ladder; the run stays green and the pack is indexed.
func TestLostPackRescueWorks(t *testing.T) {
	ctx := context.Background()
	be := newMemBackend()
	r := newTestRepo(t, be, 1<<20)
	data := testBlobs("incompressible", 1, 1<<20, 4)[0]
	be.failNext = 1 // the upload fails; the immediate rescue succeeds
	if _, _, err := r.SaveBlob(ctx, DataBlob, data); err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatalf("Flush after a rescued upload: %v", err)
	}
	if n := len(r.Index().Packs()); n == 0 {
		t.Error("no pack indexed after the rescue")
	}
	got, err := r.LoadBlob(ctx, DataBlob, Hash(data))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("load after the rescue: %d bytes, %v", len(got), err)
	}
	if err := r.UploadErr(); err != nil {
		t.Errorf("UploadErr after the rescue: %v", err)
	}
}

// a pack that survives the immediate rescue is rescued by Flush: the index
// is written and the run ends green.
func TestLostPackRescueInFlush(t *testing.T) {
	ctx := context.Background()
	be := newMemBackend()
	r := newTestRepo(t, be, 1<<20)
	data := testBlobs("incompressible", 1, 1<<20, 5)[0]
	be.failNext = 2 // the upload and its immediate rescue fail
	if _, _, err := r.SaveBlob(ctx, DataBlob, data); err != nil {
		t.Fatal(err)
	}
	r.waitUploads()
	_ = lostPackOf(t, r)
	if err := r.Flush(ctx); err != nil {
		t.Fatalf("Flush rescue: %v, want nil", err)
	}
	got, err := r.LoadBlob(ctx, DataBlob, Hash(data))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("load after the Flush rescue: %d bytes, %v", len(got), err)
	}
	if err := r.UploadErr(); err != nil {
		t.Errorf("UploadErr after the Flush rescue: %v", err)
	}
}

// I3: of three packs the middle one is lost for good; the later pack is
// indexed and readable, the lost one is absent, the error names only it.
func TestLostPackChainSkipsTheHole(t *testing.T) {
	ctx := context.Background()
	be := &markerBackend{memBackend: newMemBackend()}
	r := newTestRepo(t, be, 1<<20)
	if err := r.SetCompression(CompressionOff); err != nil {
		t.Fatal(err)
	}
	marker := []byte("LOST-PACK-TWO-MARKER-0123456789")
	b1 := testBlobs("incompressible", 1, 1<<20, 6)[0]
	b2 := testBlobs("incompressible", 1, 1<<20, 7)[0]
	copy(b2[1000:], marker)
	b3 := testBlobs("incompressible", 1, 1<<20, 8)[0]
	if _, _, err := r.SaveBlob(ctx, DataBlob, b1); err != nil {
		t.Fatal(err)
	}
	r.waitUploads()
	be.setMarker(marker)
	if _, _, err := r.SaveBlob(ctx, DataBlob, b2); err != nil {
		t.Fatal(err)
	}
	r.waitUploads()
	if _, _, err := r.SaveBlob(ctx, DataBlob, b3); err != nil {
		t.Fatal(err)
	}
	r.waitUploads()
	err := r.Flush(ctx)
	if !errors.Is(err, ErrIncomplete) {
		t.Fatalf("Flush: %v, want ErrIncomplete", err)
	}
	lp := lostPackOf(t, r)
	if !strings.Contains(err.Error(), "1 pack(s) missing:") || !strings.Contains(err.Error(), lp.id.Short()) {
		t.Errorf("error text %q does not name exactly the lost pack %s", err, lp.id.Short())
	}
	if _, ok := r.Index().Packs()[lp.id]; ok {
		t.Error("the lost pack is in the index")
	}
	if n := len(r.Index().Packs()); n != 2 {
		t.Errorf("%d packs indexed, want the 2 good ones", n)
	}
	got, err := r.LoadBlob(ctx, DataBlob, Hash(b3))
	if err != nil || !bytes.Equal(got, b3) {
		t.Fatalf("load the later pack's blob: %d bytes, %v", len(got), err)
	}
	if _, err := r.LoadBlob(ctx, DataBlob, Hash(b2)); err == nil {
		t.Error("blob of the lost pack is readable")
	}
}

// I6: a pack holding two guest epochs makes GuestDone report the loss for
// both guests; IncompleteGuests names both epochs.
func TestGuestDoneBlamesBothGuestsOfOnePack(t *testing.T) {
	ctx := context.Background()
	be := newMemBackend()
	r := newTestRepo(t, be, 1<<20)
	if err := r.SetCompression(CompressionOff); err != nil {
		t.Fatal(err)
	}
	a := testBlobs("incompressible", 1, 512<<10, 9)[0]
	b := testBlobs("incompressible", 1, 512<<10, 10)[0]
	g1 := r.BeginGuest()
	if _, _, err := r.SaveBlob(ctx, DataBlob, a); err != nil {
		t.Fatal(err)
	}
	g2 := r.BeginGuest()
	be.failPacks = be.packs + 1 // the shared pack fails for good
	if _, _, err := r.SaveBlob(ctx, DataBlob, b); err != nil {
		t.Fatal(err)
	}
	r.waitUploads()
	if err := r.GuestDone(ctx); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("GuestDone for the second guest: %v, want ErrIncomplete", err)
	}
	// The earlier guest's barrier reports the same pack as well.
	r.mu.Lock()
	r.curGuest = g1
	r.mu.Unlock()
	if err := r.GuestDone(ctx); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("GuestDone for the first guest: %v, want ErrIncomplete", err)
	}
	if got := r.IncompleteGuests(); !slices.Equal(got, []uint64{g1, g2}) {
		t.Errorf("IncompleteGuests = %v, want [%d %d]", got, g1, g2)
	}
}

// A loss in one guest's pack does not fail another guest's GuestDone.
func TestGuestDoneIgnoresOtherGuests(t *testing.T) {
	ctx := context.Background()
	be := newMemBackend()
	r := newTestRepo(t, be, 1<<20)
	if err := r.SetCompression(CompressionOff); err != nil {
		t.Fatal(err)
	}
	a := testBlobs("incompressible", 1, 1<<20, 11)[0]
	be.failPacks = be.packs + 1
	g1 := r.BeginGuest()
	if _, _, err := r.SaveBlob(ctx, DataBlob, a); err != nil {
		t.Fatal(err)
	}
	r.waitUploads()
	if err := r.GuestDone(ctx); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("GuestDone for the lost guest: %v, want ErrIncomplete", err)
	}
	g2 := r.BeginGuest()
	b := testBlobs("incompressible", 1, 64<<10, 12)[0]
	if _, _, err := r.SaveBlob(ctx, DataBlob, b); err != nil {
		t.Fatal(err)
	}
	if err := r.GuestDone(ctx); err != nil {
		t.Fatalf("GuestDone for the other guest: %v, want nil", err)
	}
	if got := r.IncompleteGuests(); !slices.Equal(got, []uint64{g1}) {
		t.Errorf("IncompleteGuests = %v, want [%d]", got, g1)
	}
	_ = g2
}

// BlobWriter.Close reports a pack lost after the writer opened, on the
// sequential (workers == 1) path as well as on the parallel one.
func TestBlobWriterCloseReportsLoss(t *testing.T) {
	for _, workers := range []int{1, 4} {
		t.Run(map[int]string{1: "one worker", 4: "four workers"}[workers], func(t *testing.T) {
			ctx := context.Background()
			be := newMemBackend()
			r := newTestRepo(t, be, 1<<20)
			if err := r.SetCompression(CompressionOff); err != nil {
				t.Fatal(err)
			}
			w, err := NewBlobWriter(ctx, r, workers)
			if err != nil {
				t.Fatal(err)
			}
			be.failPacks = be.packs + 1
			blob := testBlobs("incompressible", 1, 1<<20, 13)[0]
			if _, _, err := w.Save(ctx, DataBlob, blob); err != nil {
				t.Fatalf("save: %v", err)
			}
			if err := w.Close(); !errors.Is(err, ErrIncomplete) {
				t.Fatalf("Close: %v, want ErrIncomplete", err)
			}
		})
	}
}
