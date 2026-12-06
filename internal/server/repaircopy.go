package server

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/max-zit/backupzit/internal/agentcap"
	"slices"
)

// repairFromCopyFlag in the paths of a repo-repair run: restore the lost
// data from the copy named by the run's source columns first.
const repairFromCopyFlag = "from-copy"

// repairCopy is the backup copy a repair of a job's repository can read
// lost data from: the copy job that has the job as its source.
type repairCopy struct {
	Job    Job
	Target Target
	URL    string // the copy's repository
}

// repairCopyFor finds the copy job of the job a data check ran for. Nothing
// is returned (nil) when there is none, the job's backups go to several
// repositories (split VMware parts), or the check ran on another repository
// than the one the copy job reads (then the copy is of other data).
func (s *Store) repairCopyFor(ctx context.Context, check Run) *repairCopy {
	if check.JobID == nil || check.TargetID == nil {
		return nil
	}
	src, err := s.GetJob(ctx, *check.JobID)
	if err != nil || src.Kind == JobCopy || s.copyParts(ctx, src) != nil {
		return nil
	}
	srcTarget, err := s.GetTarget(ctx, src.TargetID)
	if err != nil {
		return nil
	}
	srcAgent, err := s.GetAgent(ctx, src.AgentID)
	if err != nil {
		return nil
	}
	dir, err := s.jobRepoDir(ctx, src, srcAgent)
	if err != nil {
		return nil
	}
	da := Agent{RepoDir: dir}
	if repoURL(srcTarget, da) != check.RepoURL || srcTarget.ID != *check.TargetID {
		return nil
	}
	jobs, err := s.ListJobs(ctx)
	if err != nil {
		return nil
	}
	for _, j := range jobs {
		if j.Kind != JobCopy || j.SourceJobID == nil || *j.SourceJobID != src.ID {
			continue
		}
		dst, err := s.GetTarget(ctx, j.TargetID)
		if err != nil {
			continue
		}
		return &repairCopy{Job: j, Target: dst, URL: repoURL(dst, da)}
	}
	return nil
}

// errNoRepairCopy answers a repair from a copy when no copy job exists.
var errNoRepairCopy = errors.New("No backup copy job has this job as its source: there is no copy to restore the lost data from. Create a copy job first, or repair without a copy.")

// repairPayload is what a repair that waits for approval carries.
type repairPayload struct {
	FromCopy bool `json:"from_copy,omitempty"`
}

func (s *Store) repairFromCopyAgentOK(ctx context.Context, c *repairCopy) error {
	if a, err := s.GetAgent(ctx, c.Job.AgentID); err == nil && agentOlder(a, agentcap.RepairFromCopy) {
		return errors.New("the agent of the copy job on " + a.Hostname + " (" + a.Version + ") cannot restore from a copy yet; update it to " + agentcap.RepairFromCopy + " or newer")
	}
	return nil
}

func decodeRepairPayload(b []byte) repairPayload {
	var p repairPayload
	_ = json.Unmarshal(b, &p)
	return p
}

// wantsFromCopy tells whether a queued repair restores from a copy.
func wantsFromCopy(run Run) bool { return slices.Contains(run.Paths, repairFromCopyFlag) }

// repairCopyOffer is the copy the run page offers a repair from: only for a
// data check that found damaged packs (nil otherwise, or when the copy
// job's agent is too old to restore).
func (s *Server) repairCopyOffer(ctx context.Context, run Run) *repairCopy {
	if run.Kind != "repo-check" || damagedPacks(run) == 0 {
		return nil
	}
	c := s.store.repairCopyFor(ctx, run)
	if c == nil || s.store.repairFromCopyAgentOK(ctx, c) != nil {
		return nil
	}
	return c
}
