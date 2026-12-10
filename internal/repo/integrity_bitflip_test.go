package repo

import (
	"bytes"
	"context"
	"math/rand"
	"strings"
	"testing"
)

// TestEveryFlippedBitInAPackIsDetected: a single bit flipped anywhere in a
// stored pack (blob bytes, header or trailer) is never read as good data:
// VerifyPack fails, and so does every LoadBlob whose bytes it touches. Run
// for plain and encrypted repositories, with compressible and random blobs.
func TestEveryFlippedBitInAPackIsDetected(t *testing.T) {
	for _, pw := range []string{"", "secret"} {
		name := "plain"
		var opts []Option
		if pw != "" {
			name, opts = "encrypted", []Option{Password(pw)}
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			be := newMemBackend()
			r := newTestRepo(t, be, 1<<20, opts...)
			rng := rand.New(rand.NewSource(1))
			rnd := make([]byte, 3000)
			rng.Read(rnd)
			blobs := [][]byte{rnd, bytes.Repeat([]byte("abcd"), 2000), []byte("x")}
			ids := make([]ID, len(blobs))
			for i, b := range blobs {
				id, _, err := r.SaveBlob(ctx, DataBlob, b)
				if err != nil {
					t.Fatal(err)
				}
				ids[i] = id
			}
			if err := r.Flush(ctx); err != nil {
				t.Fatal(err)
			}
			packs, err := r.ListPacks(ctx)
			if err != nil || len(packs) != 1 {
				t.Fatalf("packs %v %v", packs, err)
			}
			good := be.objs[packName(packs[0])]
			if _, err := r.VerifyPack(ctx, packs[0]); err != nil {
				t.Fatalf("clean pack: %v", err)
			}
			for pos := 0; pos < len(good); pos++ {
				bad := append([]byte(nil), good...)
				bad[pos] ^= 1 << uint(pos%8)
				be.objs[packName(packs[0])] = bad
				if _, err := r.VerifyPack(ctx, packs[0]); err == nil {
					t.Fatalf("bit flip at byte %d of %d not detected by VerifyPack", pos, len(good))
				}
				// LoadBlob must never return wrong bytes: error or the exact original.
				for i, id := range ids {
					got, err := r.LoadBlob(ctx, DataBlob, id)
					if err == nil && !bytes.Equal(got, blobs[i]) {
						t.Fatalf("flip at %d: blob %d returned wrong data without error", pos, i)
					}
				}
			}
			// A flip inside a blob's stored bytes makes that blob unreadable.
			be.objs[packName(packs[0])] = append([]byte(nil), good...)
			loc, _ := r.idx.Lookup(BlobHandle{Type: DataBlob, ID: ids[0]})
			bad := append([]byte(nil), good...)
			bad[loc.Offset+loc.Length/2] ^= 0x10
			be.objs[packName(packs[0])] = bad
			if _, err := r.LoadBlob(ctx, DataBlob, ids[0]); err == nil || !strings.Contains(err.Error(), "blob") {
				t.Fatalf("damaged blob read without error: %v", err)
			}
			// Truncation is detected too.
			for _, n := range []int{0, 3, len(good) / 2, len(good) - 1} {
				be.objs[packName(packs[0])] = good[:n]
				if _, err := r.VerifyPack(ctx, packs[0]); err == nil {
					t.Fatalf("pack cut to %d bytes verified", n)
				}
			}
		})
	}
}

// TestTreeCacheDoesNotShareTrees: LoadTree returns an independent Tree on
// every call, so a caller that changes one cannot alter what the next reads.
func TestTreeCacheDoesNotShareTrees(t *testing.T) {
	ctx := context.Background()
	r := newTestRepo(t, newMemBackend(), 1<<20)
	id, err := r.SaveTree(ctx, &Tree{Nodes: []Node{{Name: "a", Type: NodeFile, Size: 1, Content: []ID{Hash([]byte("c"))}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	t1, err := r.LoadTree(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	t1.Nodes[0].Name, t1.Nodes[0].Size, t1.Nodes[0].Content[0] = "zzz", 99, ID{}
	t2, err := r.LoadTree(ctx, id) // from the cache
	if err != nil {
		t.Fatal(err)
	}
	if t2.Nodes[0].Name != "a" || t2.Nodes[0].Size != 1 || t2.Nodes[0].Content[0] != Hash([]byte("c")) {
		t.Fatalf("second LoadTree saw the first caller's changes: %+v", t2.Nodes[0])
	}
	// Whatever the cache keeps for the tree still hashes to its ID (the
	// cache is verified on every use; see treecache_test.go).
	if b, ok := r.cachedTree(id); ok && Hash(b) != id {
		t.Fatal("cached tree bytes do not match their ID")
	}
}
