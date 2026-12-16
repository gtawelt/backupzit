package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/repo"
	"github.com/max-zit/backupzit/internal/restorer"
)

// RecoverFlowOptions describes a recover run: verify the unindexed packs
// (needed before saving), keep only Roots (recovered-<id> or the start
// of its id), and either restore the files into RestoreTo (writing
// nothing to the repository) or save them as one snapshot.
type RecoverFlowOptions struct {
	Verify    bool
	Roots     []string
	RestoreTo string
	Save      bool
	Hostname  string
	Paths     []string
	Version   string
}

// RecoveredRestore is what a restore of recovered folders did.
type RecoveredRestore struct {
	Files    uint64
	Dirs     uint64
	Bytes    uint64
	Errors   []string
	Duration time.Duration
}

// RecoverFlowResult is what a RecoverFlow found and did. Result is set
// whenever the repository was searched; Restored when the restore ran to
// its summary, Saved when the snapshot was saved.
type RecoverFlowResult struct {
	Result   *repo.RecoverResult
	Restored *RecoveredRestore
	Saved    *repo.Snapshot
}

// RecoverFlow finds the finished folders of an interrupted file backup
// in r (kept to opts.Roots when set), then restores or saves them as
// opts asks. It refuses when no finished folder was found.
func RecoverFlow(ctx context.Context, r *repo.Repository, opts RecoverFlowOptions) (*RecoverFlowResult, error) {
	res, err := r.RecoverPartial(ctx, repo.RecoverOptions{Verify: opts.Verify})
	if err != nil {
		return nil, err
	}
	if len(opts.Roots) > 0 {
		var keep []repo.RecoveredRoot
		for _, root := range res.Roots {
			for _, want := range opts.Roots {
				want = strings.TrimPrefix(strings.ToLower(want), "recovered-")
				if want != "" && strings.HasPrefix(root.Tree.String(), want) {
					keep = append(keep, root)
					break
				}
			}
		}
		res.Roots = keep
	}
	out := &RecoverFlowResult{Result: res}
	switch {
	case len(res.Roots) == 0:
		return out, errors.New("no finished folders of an interrupted backup were found")
	case opts.RestoreTo != "":
		st, err := RestoreRecovered(ctx, r, res, opts.RestoreTo)
		out.Restored = st
		return out, err
	case opts.Save:
		sn, err := r.SaveRecovered(ctx, res, repo.SaveRecoveredOptions{Hostname: opts.Hostname, Paths: opts.Paths, Version: opts.Version})
		if err != nil {
			return out, err
		}
		out.Saved = sn
		return out, nil
	}
	return out, nil
}

// RestoreRecovered restores each root into dir below its real path, else
// into dir/recovered-<id>, with the ordinary restore, leaving out the
// incomplete files. It returns nil stats only when it stopped before
// the summary; a finished restore with errors returns both.
func RestoreRecovered(ctx context.Context, r *repo.Repository, res *repo.RecoverResult, dir string) (*RecoveredRestore, error) {
	start := time.Now()
	var files, dirs, bytes uint64
	var errs []string
	for i := range res.Roots {
		root := &res.Roots[i]
		target := filepath.Join(dir, root.Name)
		if repo.PlainComps(root.Comps) {
			target = filepath.Join(append([]string{dir}, root.Comps...)...)
		}
		if err := os.MkdirAll(target, 0o700); err != nil {
			return nil, err
		}
		st, err := restorer.RunDir(ctx, r, root.RootNode(), target, restorer.Options{Leave: res.Leave})
		if st != nil {
			files += st.Files
			dirs += st.Dirs
			bytes += st.Bytes
			errs = append(errs, st.Errors...)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", root.Name, err)
		}
	}
	out := &RecoveredRestore{Files: files, Dirs: dirs, Bytes: bytes, Errors: errs, Duration: time.Since(start)}
	if len(errs) > 0 {
		return out, fmt.Errorf("restore finished with %d errors", len(errs))
	}
	return out, nil
}
