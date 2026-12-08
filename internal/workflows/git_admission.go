package workflows

import (
	"context"
	"fmt"
	"os"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
)

func resolveWorkflowEntries(ctx context.Context, h GitExecutionHost, workspace string, entries []RepoEntry, runBase *string, home string) []RepoEntry {
	entries = cloneRepos(entries)
	for i := range entries {
		entry := &entries[i]
		var found *WorkflowGitRepo
		if repo, e := h.GetRepo(ctx, entry.Repo); e == nil {
			found = &repo
		} else if rows, e := h.ListAllRepos(ctx); e == nil {
			for j := range rows {
				r := rows[j]
				if r.Name == entry.Repo {
					if found == nil || r.WorkspaceID == workspace {
						copy := r
						found = &copy
					}
					if r.WorkspaceID == workspace {
						break
					}
				}
			}
		}
		if found == nil {
			hint := entry.Repo
			if entry.Kind == "worktree" {
				hint = entry.Name
			}
			if id := resolveWorkflowRepoPath(ctx, h, workspace, hint, home); id != nil {
				if repo, e := h.GetRepo(ctx, *id); e == nil {
					found = &repo
				}
			}
		}
		if found == nil {
			entry.Error = ptrString("no registered repo matches '" + entry.Repo + "'")
			continue
		}
		entry.RepoID = &found.ID
		entry.RepoName = &found.Name
		switch entry.Kind {
		case "worktree":
			wt := expandAgentTilde(entry.Name, home)
			if info, e := os.Stat(wt); e != nil || !info.IsDir() {
				entry.Error = ptrString("worktree path does not exist: " + wt)
				continue
			}
			entry.Worktree = &wt
		case "branch":
			git := h.OpenWorktree(ctx, found.Path)
			var wt *string
			if !nilInterface(git) {
				wt = git.WorktreeForBranch(ctx, entry.Name)
				if wt == nil {
					if current, e := git.CurrentBranch(ctx); e == nil && current == entry.Name {
						wt = &found.Path
					}
				}
				git.Close()
			}
			if wt == nil {
				entry.Error = ptrString(fmt.Sprintf("branch '%s' is not checked out anywhere in %s", entry.Name, entry.Repo))
				continue
			}
			entry.Worktree = wt
		default:
			entry.Error = ptrString("unknown repos entry type '" + entry.Kind + "' (want branch|worktree)")
			continue
		}
		if entry.Base == nil {
			entry.Base = entry.Source
		}
		if entry.Base == nil {
			entry.Base = runBase
		}
		if entry.Base == nil && entry.Worktree != nil {
			git := h.OpenWorktree(ctx, *entry.Worktree)
			if !nilInterface(git) {
				entry.Base = git.DefaultBranch(ctx)
				git.Close()
			}
		}
	}
	return entries
}

func resolveWorkflowBase(ctx context.Context, h GitExecutionHost, root, base string) *string {
	git := h.OpenWorktree(ctx, root)
	if nilInterface(git) {
		return nil
	}
	defer git.Close()
	if commit, e := git.RevParse(ctx, base); e == nil {
		return &commit
	}
	remote := "origin/" + base
	if commit, e := git.RevParse(ctx, remote); e == nil {
		return &commit
	}
	if !FetchableWorkflowBranch(base) {
		return nil
	}
	if _, e := git.RunAutomation(ctx, []string{"fetch", "--no-tags", "origin", "+refs/heads/" + base + ":refs/remotes/origin/" + base}, true); e != nil {
		return nil
	}
	if commit, e := git.RevParse(ctx, remote); e == nil {
		return &commit
	}
	return nil
}

// provisionWorkflowWorktrees creates only fresh linked worktrees under the
// trusted data dir. It never checks out, resets or switches a user's
// registered main checkout.
func provisionWorkflowWorktrees(ctx context.Context, h GitExecutionHost, runID string, entries []RepoEntry, dataDir string) (*string, []string) {
	var primary *string
	failures := []string{}
	for i := range entries {
		entry := &entries[i]
		if entry.Error != nil || entry.RepoID == nil || entry.Base == nil || entry.Worktree == nil {
			continue
		}
		base := strings.TrimSpace(*entry.Base)
		if base == "" {
			continue
		}
		repo, e := h.GetRepo(ctx, *entry.RepoID)
		if e != nil {
			continue
		}
		if !transcript.PathEqual(canonicalWorkflowPath(*entry.Worktree), canonicalWorkflowPath(repo.Path)) {
			continue
		}
		commit := resolveWorkflowBase(ctx, h, repo.Path, base)
		if commit == nil {
			failures = append(failures, fmt.Sprintf("base branch '%s' was not found in %s (neither locally nor as origin/%s) — fetch it or fix the run's base", base, repo.Name, base))
			continue
		}
		path := filepath.Join(dataDir, "workflow-runs", runID, Slug(repo.Name))
		git := h.OpenWorktree(ctx, repo.Path)
		if nilInterface(git) {
			failures = append(failures, fmt.Sprintf("could not create an isolated worktree of %s @ %s: git runtime is not installed", repo.Name, base))
			continue
		}
		_, e = git.WorktreeAddIfAbsent(ctx, path, "otto-wf/"+runID, *commit)
		git.Close()
		if e != nil {
			failures = append(failures, fmt.Sprintf("could not create an isolated worktree of %s @ %s: %s", repo.Name, base, e))
			continue
		}
		entry.Worktree = &path
		if primary == nil {
			copy := path
			primary = &copy
		}
	}
	return primary, failures
}
