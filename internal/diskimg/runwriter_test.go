package diskimg

import (
	"bytes"
	"context"
	"math/rand"
	"testing"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
)

// countDisk counts the WriteAt calls.
type countDisk struct {
	memDisk
	writes int
}

func (d *countDisk) WriteAt(p []byte, off int64) (int, error) {
	d.writes++
	return d.memDisk.WriteAt(p, off)
}

// TestWriteCoalesces: consecutive blocks are written with few calls, holes
// (empty blocks) are left alone, and the result is byte-identical.
func TestWriteCoalesces(t *testing.T) {
	ctx := context.Background()
	be, err := backend.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r, err := repo.Init(ctx, be)
	if err != nil {
		t.Fatal(err)
	}
	const size = 40*BlockSize + 4096 // short last block
	src := &memDisk{b: make([]byte, size)}
	rng := rand.New(rand.NewSource(7))
	rng.Read(src.b[0 : 20*BlockSize])            // 20 blocks in a row (more than one run of 8 MiB)
	rng.Read(src.b[25*BlockSize : 27*BlockSize]) // a second run behind a hole
	rng.Read(src.b[40*BlockSize:])               // the short last block
	img, err := Store(ctx, r, src, size, 0, "d", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	out := &countDisk{memDisk: memDisk{b: make([]byte, size)}}
	if err := Write(ctx, r, &img, out, false, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.b, src.b) {
		t.Fatal("restored disk differs")
	}
	// 20 blocks = 8+8+4 MiB, 2 blocks, 1 short block.
	if out.writes != 5 {
		t.Errorf("%d WriteAt calls, want 5 (was 23 without coalescing)", out.writes)
	}
	// With writeZeros the whole disk is one stream: 41 blocks in 6 calls.
	out = &countDisk{memDisk: memDisk{b: bytes.Repeat([]byte{0xee}, size)}}
	if err := Write(ctx, r, &img, out, true, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.b, src.b) {
		t.Fatal("restored disk with zeros differs")
	}
	if out.writes != 6 {
		t.Errorf("writeZeros: %d WriteAt calls, want 6", out.writes)
	}
}
