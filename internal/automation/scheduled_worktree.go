package automation

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const keepScheduledWorktrees = 3

// resolveCWD is called only after execute holds its run permit. Worktree
// isolation is a git-working-tree choice, not a filesystem security boundary.
func (s *ScheduledService) resolveCWD(ctx context.Context, task ScheduledTask) (string, error) {
	dir := strings.TrimSpace(task.CWD)
	present := false
	if dir != "" {
		if st, e := os.Stat(dir); e == nil && st.IsDir() {
			present = true
		}
	}
	switch PlanCWD(task.Sandbox, present) {
	case CWDWorktree:
		if wt := s.makeWorktree(ctx, task, dir); wt != nil {
			return *wt, nil
		}
		if _, e := os.Stat(filepath.Join(dir, ".git")); e == nil {
			return "", internal("could not create the isolated worktree in " + dir + " — refusing to run in your checkout (see the daemon log for the git error)")
		}
		return dir, nil
	case CWDDir:
		return dir, nil
	}
	scratch := filepath.Join(s.taskDir(task.ID), "work")
	if e := os.MkdirAll(scratch, 0755); e != nil {
		return "", internal("create scratch dir: " + e.Error())
	}
	return scratch, nil
}
func shortTaskID(id string) string {
	v := id[:min(8, len(id))]
	if !utf8.ValidString(v) {
		panic("scheduled task id prefix is not a UTF-8 character boundary")
	}
	return v
}
func (s *ScheduledService) makeWorktree(ctx context.Context, task ScheduledTask, repo string) *string {
	git := automationGitHost().OpenWorktree(ctx, repo)
	defer git.Close()
	base, e := git.CurrentBranch(ctx)
	if e != nil {
		base = "HEAD"
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	branch := "otto/scheduled/" + shortTaskID(task.ID) + "/" + stamp
	dir := filepath.Join(s.taskDir(task.ID), "worktrees")
	path := filepath.Join(dir, stamp)
	if e = git.WorktreeAdd(ctx, path, branch, base); e != nil {
		slog.Warn("scheduled task: worktree add failed; running in repo", "task", task.ID, "repo", repo, "error", e)
		return nil
	}
	gcScheduledWorktreesWith(ctx, git, task.ID, dir, keepScheduledWorktrees)
	return &path
}
func worktreeStampsToRemove(dir string, keep int) []string {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return nil
	}
	stamps := []string{}
	for _, entry := range entries {
		if !utf8.ValidString(entry.Name()) {
			continue
		}
		if st, e := os.Stat(filepath.Join(dir, entry.Name())); e == nil && st.IsDir() {
			stamps = append(stamps, entry.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(stamps)))
	if keep < 0 {
		keep = 0
	}
	if len(stamps) <= keep {
		return []string{}
	}
	return stamps[keep:]
}
func gcScheduledWorktreesWith(ctx context.Context, git AutomationGitWorktree, id, dir string, keep int) {
	for _, stamp := range worktreeStampsToRemove(dir, keep) {
		if component(stamp) != stamp {
			continue
		}
		path := filepath.Join(dir, stamp)
		if !strings.HasPrefix(path, dir+string(os.PathSeparator)) {
			continue
		}
		branch := "otto/scheduled/" + shortTaskID(id) + "/" + stamp
		_ = git.WorktreeRemove(ctx, path)
		_ = git.DeleteBranch(ctx, branch, true)
		_ = os.RemoveAll(path)
	}
}
