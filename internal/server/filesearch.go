package server

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/api"
	"github.com/max-zit/backupzit/internal/repo"
)

// Find files: search the names of files and folders in the file backups of
// all jobs. Read-only: it reads snapshots the same way the file browser
// does. By default it looks at the latest backup of each job; "all kept
// backups" also finds files that were deleted or changed since.

const (
	searchMaxResults   = 300
	searchMaxRuns      = 400 // backups looked at in one search
	searchRunsPerJob   = 30  // with "all kept backups"
	searchTimeout      = 40 * time.Second
	searchMinQueryLen  = 2
	searchNodesPerRun  = 3_000_000
	searchRunsListSize = 5000
)

// fileMatcher matches a file or folder name: a part of the name, or a
// pattern with * and ? (not case-sensitive).
type fileMatcher struct {
	q       string
	pattern bool
}

func newFileMatcher(q string) (fileMatcher, error) {
	q = strings.ToLower(strings.TrimSpace(q))
	if len([]rune(q)) < searchMinQueryLen {
		return fileMatcher{}, errors.New("enter at least two characters")
	}
	m := fileMatcher{q: q, pattern: strings.ContainsAny(q, "*?")}
	if m.pattern {
		if _, err := path.Match(q, "a"); err != nil {
			return fileMatcher{}, errors.New("the pattern is not valid")
		}
	}
	return m, nil
}

func (m fileMatcher) match(name string) bool {
	name = strings.ToLower(name)
	if m.pattern {
		ok, _ := path.Match(m.q, name)
		return ok
	}
	return strings.Contains(name, m.q)
}

// searchHit is one file or folder found in a backup.
type searchHit struct {
	Name    string
	Dir     string // folder, in the syntax of the agent's system
	Link    string // folder in the file browser of the backup
	IsDir   bool
	Size    uint64
	ModTime time.Time
}

// walkTree searches the tree below id depth first. It stops at limit hits,
// at max visited entries or when ctx ends; truncated tells it did.
func walkTree(ctx context.Context, r *repo.Repository, id repo.ID, comps []string, m fileMatcher, windows bool, hits *[]searchHit, limit int, visited *int, max int) (truncated bool, err error) {
	t, err := r.LoadTree(ctx, id)
	if err != nil {
		return false, err
	}
	for i := range t.Nodes {
		n := &t.Nodes[i]
		*visited++
		if *visited > max || ctx.Err() != nil {
			return true, nil
		}
		if m.match(n.Name) {
			if len(*hits) >= limit {
				return true, nil
			}
			*hits = append(*hits, searchHit{Name: n.Name, Dir: agentSyntaxPath(comps, windows), Link: strings.Join(comps, "/"),
				IsDir: n.Type == repo.NodeDir, Size: n.Size, ModTime: n.ModTime})
		}
	}
	for i := range t.Nodes {
		n := &t.Nodes[i]
		if n.Type != repo.NodeDir || n.Subtree == nil {
			continue
		}
		sub := append(append([]string{}, comps...), n.Name)
		trunc, err := walkTree(ctx, r, *n.Subtree, sub, m, windows, hits, limit, visited, max)
		if err != nil {
			// A damaged folder must not hide the rest of the backup.
			continue
		}
		if trunc {
			return true, nil
		}
	}
	return false, nil
}

// searchRun is a backup that was searched, with what it holds.
type searchRun struct {
	Run   Run
	Hits  []searchHit
	Error string
}

// searchRuns picks the backups to search: the latest of each job, or the
// newest searchRunsPerJob of each.
func (s *Server) searchCandidates(ctx context.Context, runs []Run, all bool, agentID int64) []Run {
	perJob := map[int64]int{}
	var out []Run
	for _, run := range runs { // newest first
		if run.JobID == nil || !s.browsableFileRun(ctx, run) || (run.Status != api.StatusSuccess && run.Status != api.StatusWarning) {
			continue
		}
		if agentID != 0 && run.AgentID != agentID {
			continue
		}
		if n := perJob[*run.JobID]; (!all && n >= 1) || n >= searchRunsPerJob {
			continue
		}
		perJob[*run.JobID]++
		out = append(out, run)
		if len(out) >= searchMaxRuns {
			break
		}
	}
	return out
}

func (s *Server) handleFileSearch(w http.ResponseWriter, r *http.Request, user string) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	all := r.URL.Query().Get("scope") == "all"
	var agentID int64
	if v := r.URL.Query().Get("agent"); v != "" {
		for _, c := range v {
			if c < '0' || c > '9' || agentID > 1<<40 {
				agentID = 0
				break
			}
			agentID = agentID*10 + int64(c-'0')
		}
	}
	agents, err := s.store.ListAgents(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	data := map[string]any{"Q": q, "All": all, "AgentID": agentID, "Agents": agents, "Max": searchMaxResults}
	pd := pageData{Title: "Find files", Nav: "search", User: user, Data: data}
	if q != "" {
		m, err := newFileMatcher(q)
		if err != nil {
			pd.Error = err.Error()
			s.render(w, r, "filesearch", pd)
			return
		}
		runs, err := s.store.ListRuns(r.Context(), RunFilter{AgentID: agentID, Limit: searchRunsListSize})
		if err != nil {
			s.serverError(w, err)
			return
		}
		cands := s.searchCandidates(r.Context(), runs, all, agentID)
		// The search goes on if the browser tab is closed, like browsing does,
		// but never longer than the time limit.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), searchTimeout)
		defer cancel()
		windows := map[int64]bool{}
		var found []searchRun
		total, searched, skipped, stopped := 0, 0, 0, false
		for _, run := range cands {
			if ctx.Err() != nil || total >= searchMaxResults {
				stopped = true
				break
			}
			rp, sn, err := s.fileSnapshot(ctx, run)
			if err != nil {
				skipped++
				if all {
					continue // old backups that are gone are not worth a line
				}
				found = append(found, searchRun{Run: run, Error: friendlySearchError(err)})
				continue
			}
			win, ok := windows[run.AgentID]
			if !ok {
				win = s.runIsWindows(ctx, run)
				windows[run.AgentID] = win
			}
			var hits []searchHit
			visited := 0
			trunc, err := walkTree(ctx, rp, sn.Tree, nil, m, win, &hits, searchMaxResults-total, &visited, searchNodesPerRun)
			searched++
			if err != nil {
				skipped++
				found = append(found, searchRun{Run: run, Error: friendlySearchError(err)})
				continue
			}
			if trunc && ctx.Err() == nil && total+len(hits) < searchMaxResults {
				stopped = true // this backup is too large to read in full
			}
			if len(hits) > 0 {
				total += len(hits)
				found = append(found, searchRun{Run: run, Hits: hits})
			}
			if trunc && ctx.Err() != nil {
				stopped = true
			}
		}
		if len(cands) == 0 {
			data["NoBackups"] = true
		}
		data["Runs"], data["Total"], data["Searched"], data["Skipped"], data["Stopped"] = found, total, searched, skipped, stopped
		data["Limit"] = total >= searchMaxResults
		data["Searching"] = true
	}
	s.render(w, r, "filesearch", pd)
}

func friendlySearchError(err error) string {
	if errors.Is(err, ErrBrowseLocal) {
		return "this backup is on a disk of an agent; the console cannot read it"
	}
	return err.Error()
}
