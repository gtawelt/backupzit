package diskimg

import (
	"bytes"
	"context"
	"math/rand"
	"testing"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
)

// TestRandomDisksRestoreByteExact stores several generations of a disk (random
// holes, duplicated blocks, a short last block) in an encrypted repository and
// checks that Write restores every generation byte for byte, with and without
// zeroing, and that WriteChanges from any older generation to a newer one
// gives the same bytes.
func TestRandomDisksRestoreByteExact(t *testing.T) {
	ctx := context.Background()
	be, err := backend.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r, err := repo.Init(ctx, be, repo.Password("pw"))
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(42))
	const blocks = 37
	const size = blocks*BlockSize + 12345
	disk := &memDisk{b: make([]byte, size)}
	var gens [][]byte
	var imgs []repo.DiskImage
	for g := 0; g < 4; g++ {
		for k := 0; k < 12; k++ { // change some blocks: random, zero, or copy of another
			i := rng.Intn(blocks + 1)
			lo := i * BlockSize
			hi := min(lo+BlockSize, size)
			switch rng.Intn(3) {
			case 0:
				rng.Read(disk.b[lo:hi])
			case 1:
				clear(disk.b[lo:hi])
			default:
				j := rng.Intn(blocks) * BlockSize
				copy(disk.b[lo:hi], disk.b[j:min(j+BlockSize, size)])
			}
		}
		img, err := Store(ctx, r, disk, size, 0, "d", "test", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		gens = append(gens, append([]byte(nil), disk.b...))
		imgs = append(imgs, img)
	}
	for g := range gens {
		for _, zeros := range []bool{false, true} {
			out := &memDisk{b: make([]byte, size)}
			if !zeros { // holes stay as they are: start from the right content there
				copy(out.b, gens[g])
				for i := range out.b { // scramble non-hole data, Write must overwrite it
					if out.b[i] != 0 {
						out.b[i] ^= 0xff
					}
				}
			}
			if err := Write(ctx, r, &imgs[g], out, zeros, nil); err != nil {
				t.Fatal(err)
			}
			if !zeros {
				// Blocks that are entirely zero are left alone; compare the rest.
				for i := 0; i < size; i += BlockSize {
					hi := min(i+BlockSize, size)
					if bytes.Equal(gens[g][i:hi], make([]byte, hi-i)) {
						continue
					}
					if !bytes.Equal(out.b[i:hi], gens[g][i:hi]) {
						t.Fatalf("gen %d block %d differs", g, i/BlockSize)
					}
				}
			} else if !bytes.Equal(out.b, gens[g]) {
				t.Fatalf("gen %d (zeros) differs", g)
			}
		}
	}
	for from := range gens {
		for to := from + 1; to < len(gens); to++ {
			out := &memDisk{b: append([]byte(nil), gens[from]...)}
			if _, err := WriteChanges(ctx, r, &imgs[to], &imgs[from], out, nil); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(out.b, gens[to]) {
				t.Fatalf("WriteChanges %d -> %d differs", from, to)
			}
		}
	}
}
