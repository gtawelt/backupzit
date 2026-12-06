package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/archiver"
	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
)

// latencyBackend counts the requests to the storage and makes each one take
// rtt, like a network storage (S3, SFTP, SMB, Azure) a round trip away.
type latencyBackend struct {
	backend.Backend
	rtt   time.Duration
	calls atomic.Int64
}

func (l *latencyBackend) hit() { l.calls.Add(1); time.Sleep(l.rtt) }

func (l *latencyBackend) Load(ctx context.Context, n string) ([]byte, error) {
	l.hit()
	return l.Backend.Load(ctx, n)
}
func (l *latencyBackend) LoadRange(ctx context.Context, n string, o int64, ln int) ([]byte, error) {
	l.hit()
	return l.Backend.LoadRange(ctx, n, o, ln)
}
func (l *latencyBackend) Size(ctx context.Context, n string) (int64, error) {
	l.hit()
	return l.Backend.Size(ctx, n)
}
func (l *latencyBackend) List(ctx context.Context, d string) ([]string, error) {
	l.hit()
	return l.Backend.List(ctx, d)
}

// browseFixture makes a backup with a folder tree of the given depth and
// returns a repository that opens it over a backend with latency, the way the
// console reads a backup on network storage.
func browseFixture(tb testing.TB, rtt time.Duration) (*repo.Repository, *repo.Snapshot, *latencyBackend, string) {
	ctx := context.Background()
	src := tb.TempDir()
	dir := src
	deep := ""
	for i := 0; i < 5; i++ {
		dir = filepath.Join(dir, fmt.Sprintf("d%d", i))
		deep = deep + fmt.Sprintf("d%d/", i)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			tb.Fatal(err)
		}
		for j := 0; j < 20; j++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d.txt", j)), []byte(fmt.Sprint(i, j)), 0o644); err != nil {
				tb.Fatal(err)
			}
		}
	}
	root := tb.TempDir()
	be, err := backend.OpenLocal(root)
	if err != nil {
		tb.Fatal(err)
	}
	r, err := repo.Init(ctx, be, repo.Password(""))
	if err != nil {
		tb.Fatal(err)
	}
	sn, err := archiver.Run(ctx, r, archiver.Options{Paths: []string{src}})
	if err != nil {
		tb.Fatal(err)
	}
	r.Close()
	be2, err := backend.OpenLocal(root)
	if err != nil {
		tb.Fatal(err)
	}
	lb := &latencyBackend{Backend: be2, rtt: rtt}
	r2, err := repo.Open(ctx, lb, repo.Password(""))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { r2.Close() })
	// Browse path: the backup keeps the absolute source path as folders.
	p := ""
	for _, c := range snapshotComps(src) {
		p += c + "/"
	}
	return r2, sn, lb, p + deep
}

// browseOnce is what one page view of the file explorer does.
func browseOnce(ctx context.Context, r *repo.Repository, id repo.ID, path string) error {
	sn, err := r.LoadSnapshot(ctx, id.String())
	if err != nil {
		return err
	}
	if _, err := r.LoadTree(ctx, sn.Tree); err != nil { // fileSnapshot
		return err
	}
	_, err = listDir(ctx, r, sn, path)
	return err
}

// TestFileBrowseRequests: opening a folder of a backup on network storage
// needs few requests; reopening it (or a folder next to it) needs none.
func TestFileBrowseRequests(t *testing.T) {
	ctx := context.Background()
	r, sn, lb, path := browseFixture(t, 0)
	lb.calls.Store(0)
	if err := browseOnce(ctx, r, sn.ID, path); err != nil {
		t.Fatal(err)
	}
	first := lb.calls.Load()
	lb.calls.Store(0)
	if err := browseOnce(ctx, r, sn.ID, path); err != nil {
		t.Fatal(err)
	}
	second := lb.calls.Load()
	t.Logf("requests: first view %d, repeated view %d", first, second)
	if second != 0 {
		t.Errorf("repeated view made %d requests to the storage, want 0", second)
	}
}

// BenchmarkFileBrowse: time of one page view of the file explorer on a
// storage 10 ms away, as a repeated view of the same folder (the user
// clicking back and forth).
//
//	go test ./internal/server -run '^$' -bench FileBrowse -benchtime 20x
func BenchmarkFileBrowse(b *testing.B) {
	ctx := context.Background()
	r, sn, lb, path := browseFixture(b, 10*time.Millisecond)
	lb.calls.Store(0)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := browseOnce(ctx, r, sn.ID, path); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(lb.calls.Load())/float64(b.N), "requests/view")
}
