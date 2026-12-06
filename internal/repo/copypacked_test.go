package repo_test

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
)

// A copy hands the compressed form of a blob on instead of compressing it
// again: the blobs read back unchanged from an encrypted destination (other
// key), compressible and incompressible alike, and the destination stores no
// more than the source did.
func TestCopyReusesCompressedBlobs(t *testing.T) {
	ctx := context.Background()
	text := bytes.Repeat([]byte("copy me, I compress well. "), 4000)
	noise := make([]byte, 50<<10)
	for i := range noise {
		noise[i] = byte(i*i + i>>3)
	}
	mk := func(name, pw string) *repo.Repository {
		be, err := backend.OpenLocal(filepath.Join(t.TempDir(), name))
		if err != nil {
			t.Fatal(err)
		}
		r, err := repo.Init(ctx, be, repo.Password(pw))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	src, dst := mk("src", "one"), mk("dst", "two")
	var ids []repo.ID
	for _, d := range [][]byte{text, noise, []byte("tiny")} {
		id, _, err := src.SaveBlob(ctx, repo.DataBlob, d)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	tree, err := src.SaveTree(ctx, &repo.Tree{Nodes: []repo.Node{{Name: "f", Type: repo.NodeFile, Content: ids}}})
	if err != nil {
		t.Fatal(err)
	}
	sn := &repo.Snapshot{Tree: tree, Hostname: "h", Paths: []string{"/x"}}
	if _, err := src.SaveSnapshot(ctx, sn); err != nil {
		t.Fatal(err)
	}
	if err := src.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	srcStored := src.Stats().StoredBytes
	if _, _, err := repo.Copy(ctx, src, dst, []*repo.Snapshot{sn}, nil, &repo.CopyOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := dst.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]byte{text, noise, []byte("tiny")} {
		got, err := dst.LoadBlob(ctx, repo.DataBlob, ids[i])
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("blob %d: %v, equal %v", i, err, bytes.Equal(got, want))
		}
	}
	if got := dst.Stats().StoredBytes; got > srcStored {
		t.Fatalf("the copy stores %d bytes, the source %d: compressed again?", got, srcStored)
	}
}
