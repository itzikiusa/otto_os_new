package runwithotto

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"otto/internal/core"
)

// An entry lives only while a holder/waiter owns a reference. Release deletes
// empty entries, so completed run identifiers do not accumulate forever.
type provisionEntry struct {
	token chan struct{}
	refs  int
}

var provisioning = struct {
	sync.Mutex
	entries map[string]*provisionEntry
}{entries: map[string]*provisionEntry{}}

func lockProvision(ctx context.Context, id string) (func(), error) {
	provisioning.Lock()
	entry := provisioning.entries[id]
	if entry == nil {
		entry = &provisionEntry{token: make(chan struct{}, 1)}
		entry.token <- struct{}{}
		provisioning.entries[id] = entry
	}
	entry.refs++
	provisioning.Unlock()
	drop := func() {
		provisioning.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(provisioning.entries, id)
		}
		provisioning.Unlock()
	}
	select {
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	case <-entry.token:
	}
	return func() { entry.token <- struct{}{}; drop() }, nil
}

// ProvisionWorktree records the immutable base before attempting checkout. The
// worktree add owns its guard and lifetime independently of a dropped caller.
func (s *Service) ProvisionWorktree(ctx context.Context, run Run, repo RepoRef) (branch, worktree, base string, err error) {
	ctx, done, err := s.admit(ctx)
	if err != nil {
		return "", "", "", err
	}
	defer done()
	branch = "otto-run/" + run.ID
	worktree = filepath.Join(s.o.DataDir, "otto-runs", run.ID, "work")
	durable, err := s.repo.Get(ctx, run.ID)
	if err != nil {
		return "", "", "", err
	}
	if durable.BaseCommit != nil && *durable.BaseCommit != "" {
		base = *durable.BaseCommit
	} else {
		if s.gitHost.BranchOrWorktreeExists(ctx, repo.Path, branch, worktree) {
			return "", "", "", core.Error{Kind: core.Conflict, Detail: "existing run worktree has no recorded base — relaunch the run"}
		}
		reference := "HEAD"
		if run.BaseBranch != nil {
			reference = *run.BaseBranch
		}
		base, err = s.gitHost.RevParse(ctx, repo.Path, reference)
		if err != nil {
			return "", "", "", err
		}
		if err = s.repo.SetFields(ctx, run.ID, Patch{BaseCommit: &base, Branch: &branch, WorktreePath: &worktree}); err != nil {
			return "", "", "", err
		}
	}
	if err = s.addWorktreeGuarded(ctx, run.ID, repo.Path, worktree, branch, base); err != nil {
		return "", "", "", err
	}
	return branch, worktree, base, nil
}
func (s *Service) addWorktreeGuarded(ctx context.Context, id, repo, path, branch, base string) error {
	release, err := lockProvision(ctx, id)
	if err != nil {
		return err
	}
	// Admission and Add share the Close mutex. The detached child is joined even
	// when its original waiter disappears; it owns its LocalGit until completion.
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		release()
		return context.Canceled
	}
	s.wg.Add(1)
	s.mu.Unlock()
	result := make(chan error, 1)
	go func() {
		defer s.wg.Done()
		defer release()
		result <- s.gitHost.WorktreeAddIfAbsent(s.ctx, repo, path, branch, base)
	}()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) AwaitProvisioning(ctx context.Context, id string, budget time.Duration) bool {
	ctx, done, err := s.admit(ctx)
	if err != nil {
		return false
	}
	defer done()
	wait, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	release, err := lockProvision(wait, id)
	if err != nil {
		return false
	}
	release()
	return true
}

// RemoveWorktree preserves the branch. The stage owner must first await any
// detached provisioning, matching the source cancel/delete ordering.
func (s *Service) RemoveWorktree(ctx context.Context, run Run) {
	ctx, done, err := s.admit(ctx)
	if err != nil {
		return
	}
	defer done()
	if run.RepoPath != nil && run.WorktreePath != nil {
		_ = s.gitHost.WorktreeRemove(ctx, *run.RepoPath, *run.WorktreePath)
	}
}
