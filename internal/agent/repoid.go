package agent

import (
	"context"
	"sync"
)

// The ID of the repository a run used goes into its result
// (api.RunResult.RepoID): the console puts it into access packages, so
// the recovery tells that repository from another one at the same place
// (rotating USB disks, a repository made anew). execute puts a slot for it
// into the run's context; openRepo fills it when it opens the run's own
// repository (the location the run names, not a copy's source).
type repoIDKey struct{}

type repoIDSlot struct {
	url string
	mu  sync.Mutex
	id  string
}

// withRepoIDSlot returns ctx with a slot for the ID of the repository at
// url (a usb:// pattern stays the pattern: openRepo is given it too).
func withRepoIDSlot(ctx context.Context, url string) (context.Context, *repoIDSlot) {
	s := &repoIDSlot{url: url}
	return context.WithValue(ctx, repoIDKey{}, s), s
}

// noteRepoID records id when url is the run's repository.
func noteRepoID(ctx context.Context, url, id string) {
	s, ok := ctx.Value(repoIDKey{}).(*repoIDSlot)
	if !ok || s.url == "" || s.url != url {
		return
	}
	s.mu.Lock()
	s.id = id
	s.mu.Unlock()
}

// get returns the recorded ID, "" when the run did not open its repository.
func (s *repoIDSlot) get() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id
}
