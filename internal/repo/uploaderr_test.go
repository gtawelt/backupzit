package repo

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"testing"
)

// UploadErr now means only a broken index chain: an index write failed, so
// nothing more can be indexed. A lost pack no longer sets it (D-10): the run
// goes on and Flush reports the loss as *IncompleteError.
func TestUploadErrAfterFailedUpload(t *testing.T) {
	ctx := context.Background()
	be := newMemBackend()
	r := newTestRepo(t, be, 1<<20)
	if err := r.UploadErr(); err != nil {
		t.Fatalf("UploadErr before any upload: %v", err)
	}
	// The first VM's data reaches the storage.
	if _, _, err := r.SaveBlob(ctx, DataBlob, bytes.Repeat([]byte("vm1 block "), 200000)); err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.UploadErr(); err != nil {
		t.Fatalf("UploadErr after uploads that worked: %v", err)
	}
	// The second VM's pack is lost: the run goes on, UploadErr stays nil and
	// Flush says the run is incomplete.
	be.failPacks = be.packs + 1
	if _, _, err := r.SaveBlob(ctx, DataBlob, bytes.Repeat([]byte("vm2 block "), 200000)); err != nil {
		t.Fatalf("save after a lost pack: %v", err)
	}
	if err := r.Flush(ctx); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("Flush after a lost pack: %v, want ErrIncomplete", err)
	}
	if err := r.UploadErr(); err != nil {
		t.Fatalf("UploadErr after a lost pack: %v, want nil (the index chain is intact)", err)
	}
	// A failed index write breaks the chain: UploadErr is set and Flush
	// fails with it, so a run's VM loop starts no further VM (ErrNotStarted).
	be2 := &slowIndexBackend{memBackend: newMemBackend(), fail: true}
	r2 := newTestRepo(t, be2, 64<<10)
	blob := make([]byte, 16<<10)
	for range 100 * 4 {
		rand.Read(blob)
		if _, _, err := r2.SaveBlob(ctx, DataBlob, blob); err != nil {
			break
		}
	}
	if err := r2.UploadErr(); !errors.Is(err, errUpload) {
		t.Fatalf("UploadErr after a failed index write: %v, want the upload error", err)
	}
	if err := r2.Flush(ctx); !errors.Is(err, errUpload) {
		t.Fatalf("Flush after a failed index write: %v, want the upload error", err)
	}
}
