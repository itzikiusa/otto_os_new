package workflows

import (
	"context"
	"fmt"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"time"
)

func worktreeSessionHolds(status sessionmodel.Status, cwd, dir string, reopen bool) bool {
	if !transcript.PathStartsWith(cwd, dir) {
		return false
	}
	switch status {
	case sessionmodel.Running, sessionmodel.Working, sessionmodel.Idle:
		return true
	case sessionmodel.Reconnectable:
		return reopen
	}
	return false
}
func worktreeReopenWindow(finished *chronotime.Time, now chronotime.Time) bool {
	return finished == nil || now.Sub(*finished).NumSeconds() < 24*60*60
}
func (s *Service) gitWorktreesInUse(ctx context.Context, r WorkflowRun, dir string) bool {
	now, e := chronotime.FromTime(s.o.Clock.Now())
	if e != nil {
		return true
	}
	window := worktreeReopenWindow(r.FinishedAt, now)
	for _, node := range r.Nodes {
		for _, id := range node.Sessions {
			session, e := s.o.Agents.Manager.Get(ctx, id)
			if e != nil {
				// The saved-session repository reports an absent row as a core.Error value.
				if missing, ok := e.(core.Error); ok && missing.Kind == core.NotFound {
					continue
				}
				return true
			}
			if worktreeSessionHolds(session.Status, session.CWD, dir, window) {
				return true
			}
		}
	}
	return false
}

// Cleanup runs inside the owned driver lifetime. Close cancels its command
// context and joins the driver. Unknown/unsweepable content is always retained;
// no recursive removal follows a failed Git removal.
func (s *Service) reapGitRun(parent context.Context, runID string) {
	h := s.gitHost()
	if h == nil {
		return
	}
	s.gitCleanupMu.Lock()
	defer s.gitCleanupMu.Unlock()
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return
	}
	run, e := s.o.Store.GetRun(ctx, runID)
	if e != nil || run.Status == RunPending || run.Status == RunRunning || run.Hold != nil {
		return
	}
	dir := filepath.Join(s.o.DataDir, "workflow-runs", runID)
	info, e := os.Lstat(dir)
	if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	entries, e := os.ReadDir(dir)
	if e != nil || s.gitWorktreesInUse(ctx, run, dir) {
		return
	}
	branch := "otto-wf/" + runID
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		func() {
			wt := h.OpenWorktree(ctx, path)
			if nilInterface(wt) {
				return
			}
			defer wt.Close()
			common, e := workflowMainWorktree(ctx, h, path)
			if e != nil {
				return
			}
			root := h.OpenWorktree(ctx, common)
			if nilInterface(root) {
				return
			}
			defer root.Close()
			// Readability alone is not permission to remove an arbitrary directory.
			// Git must identify this exact path as its actual registered worktree.
			if !root.WorktreeExists(ctx, path) {
				return
			}
			if _, e = wt.CommitAllIfDirty(ctx, fmt.Sprintf("chore: preserve workflow leftovers (run %s)", runID)); e != nil {
				return
			}
			if e = root.WorktreeRemoveChecked(ctx, path, true); e != nil {
				return
			}
			if _, e = os.Lstat(path); !os.IsNotExist(e) {
				return
			}
			merged, e := root.RunRead(ctx, []string{"branch", "--merged", "HEAD", "--list", branch})
			// A tracking ref's presence alone cannot prove newer local commits were
			// pushed. Confirm reachability before deleting this owned run branch.
			pushed := false
			if root.OriginBranchExists(ctx, branch) {
				_, e := root.RunRead(ctx, []string{"merge-base", "--is-ancestor", branch, "refs/remotes/origin/" + branch})
				pushed = e == nil
			}
			if e == nil && strings.TrimSpace(merged) != "" || pushed {
				_ = root.DeleteBranch(ctx, branch, true)
			}
		}()
	}
	// Only the empty run directory can be removed. Files or retained worktrees
	// prevent removal, preserving failed removals and unknown content.
	_ = os.Remove(dir)
}
