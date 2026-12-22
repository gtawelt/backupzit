package e2e

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/max-zit/backupzit/internal/archiver"
	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/checker"
	"github.com/max-zit/backupzit/internal/repo"
	"github.com/max-zit/backupzit/internal/restorer"
)

// Whole-run benchmarks on a local repository: 1 000 small files and eight
// 16 MiB files (half of each file is text-like, so compression has work).
// Run with: go test ./internal/e2e -run xxx -bench Run -benchtime 3x
type benchSet struct {
	src  string
	size int64
}

func makeBenchSource(b *testing.B, tag uint64) benchSet {
	b.Helper()
	src := b.TempDir()
	rng := rand.New(rand.NewPCG(tag, 2))
	var total int64
	write := func(name string, n int) {
		buf := make([]byte, n)
		for i := range buf {
			if i < n/2 {
				buf[i] = "etaoin shrdlu\n"[rng.IntN(14)]
			} else {
				buf[i] = byte(rng.Uint32())
			}
		}
		d := filepath.Join(src, filepath.Dir(name))
		if err := os.MkdirAll(d, 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, name), buf, 0o600); err != nil {
			b.Fatal(err)
		}
		total += int64(n)
	}
	for i := 0; i < 1000; i++ {
		write(fmt.Sprintf("s%02d/f%04d.dat", i%25, i), 1<<10+rng.IntN(60<<10))
	}
	for i := 0; i < 8; i++ {
		write(fmt.Sprintf("big/b%d.dat", i), 16<<20)
	}
	return benchSet{src, total}
}

func benchBackupInto(b *testing.B, s benchSet) (*repo.Repository, *repo.Snapshot) {
	b.Helper()
	ctx := context.Background()
	be, err := backend.OpenLocal(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	r, err := repo.Init(ctx, be)
	if err != nil {
		b.Fatal(err)
	}
	sn, err := archiver.Run(ctx, r, archiver.Options{Paths: []string{s.src}, Hostname: "h", Version: "bench"})
	if err != nil {
		b.Fatal(err)
	}
	return r, sn
}

func BenchmarkRunBackup(b *testing.B) {
	s := makeBenchSource(b, 1)
	b.SetBytes(s.size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		be, _ := backend.OpenLocal(b.TempDir())
		r, err := repo.Init(context.Background(), be)
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if _, err := archiver.Run(context.Background(), r, archiver.Options{Paths: []string{s.src}, Hostname: "h", Version: "bench"}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRunRestore(b *testing.B) {
	s := makeBenchSource(b, 1)
	r, sn := benchBackupInto(b, s)
	b.SetBytes(s.size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		dst := b.TempDir()
		b.StartTimer()
		st, err := restorer.Run(context.Background(), r, sn, restorer.Options{Target: dst})
		if err != nil {
			b.Fatal(err)
		}
		// A restore that skipped files is not a fast restore.
		if len(st.Errors) > 0 {
			b.Fatal(st.Errors)
		}
	}
}

func BenchmarkRunCheckData(b *testing.B) {
	s := makeBenchSource(b, 1)
	r, _ := benchBackupInto(b, s)
	b.SetBytes(s.size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := checker.Run(context.Background(), r, checker.Options{ReadData: true})
		if err != nil || !res.OK() {
			b.Fatal(err, res.Errors)
		}
	}
}

func BenchmarkRunCopy(b *testing.B) {
	s := makeBenchSource(b, 1)
	r, sn := benchBackupInto(b, s)
	b.SetBytes(s.size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		be, _ := backend.OpenLocal(b.TempDir())
		dst, err := repo.Init(context.Background(), be)
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if _, _, err := repo.Copy(context.Background(), r, dst, []*repo.Snapshot{sn}, nil, &repo.CopyOptions{}); err != nil {
			b.Fatal(err)
		}
	}
}

// Prune after the first of two different snapshots is forgotten.
func BenchmarkRunPrune(b *testing.B) {
	ctx := context.Background()
	s1, s2 := makeBenchSource(b, 1), makeBenchSource(b, 2)
	b.SetBytes(s1.size)
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		be, _ := backend.OpenLocal(b.TempDir())
		r, err := repo.Init(ctx, be)
		if err != nil {
			b.Fatal(err)
		}
		sn1, err := archiver.Run(ctx, r, archiver.Options{Paths: []string{s1.src}, Hostname: "h", Version: "bench"})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := archiver.Run(ctx, r, archiver.Options{Paths: []string{s2.src}, Hostname: "h", Version: "bench"}); err != nil {
			b.Fatal(err)
		}
		if err := r.RemoveSnapshot(ctx, sn1.ID); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if _, err := r.Prune(ctx, repo.PruneOptions{}); err != nil {
			b.Fatal(err)
		}
	}
}
