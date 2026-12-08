//go:build (darwin || linux) && cgo && !otto_git_plugin_only

package workflows

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"otto/internal/chronotime"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkflowGitCleanupPrivatePreservesWorkAndFailedRemoval(t *testing.T) {
	for _, mode := range []string{"empty-merged", "dirty-unpushed", "stale-origin", "remove-failure", "unreadable-worktree"} {
		t.Run(mode, func(t *testing.T) {
			s, store, repo, root := gitWorkflowFixture(t)
			ctx := context.Background()
			wf, e := store.Create(ctx, "w", "Cleanup", "", "", Graph{}, "u")
			if e != nil {
				t.Fatal(e)
			}
			run, e := store.CreateRun(ctx, wf.ID, "w", nil, strPtr("u"))
			if e != nil {
				t.Fatal(e)
			}
			entries := []RepoEntry{{Repo: repo.ID, RepoID: &repo.ID, Kind: "worktree", Name: root, Worktree: &root, Base: strPtr("main")}}
			primary, failures := s.o.Git.provision(ctx, run.ID, entries, s.o.DataDir)
			if primary == nil || len(failures) > 0 {
				t.Fatal(primary, failures)
			}
			branch := "otto-wf/" + run.ID
			if mode != "empty-merged" && mode != "unreadable-worktree" {
				if e := os.WriteFile(filepath.Join(*primary, "leftover.txt"), []byte("preserve this work\n"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			if mode == "stale-origin" {
				workflowFixtureGit(t, root, "update-ref", "refs/remotes/origin/"+branch, "HEAD")
			}
			if mode == "remove-failure" {
				binary, e := exec.LookPath("git")
				if e != nil {
					t.Fatal(e)
				}
				script := filepath.Join(t.TempDir(), "private-git-reject-remove")
				text := "#!/bin/sh\ncase \" $* \" in *\" worktree remove \"*) echo private-removal-denied >&2; exit 1;; esac\nexec '" + strings.ReplaceAll(binary, "'", "'\\''") + "' \"$@\"\n"
				if e := os.WriteFile(script, []byte(text), 0700); e != nil {
					t.Fatal(e)
				}
				s.o.Git.Options.GitBinary = script
			}
			if mode == "unreadable-worktree" {
				if e := os.Remove(filepath.Join(*primary, ".git")); e != nil {
					t.Fatal(e)
				}
				if e := os.WriteFile(filepath.Join(*primary, "keep.txt"), []byte("unknown content\n"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			if _, e := store.UpdateRun(ctx, run.ID, RunSuccess, nil, nil, true); e != nil {
				t.Fatal(e)
			}
			s.reapGitRun(ctx, run.ID)
			_, pathError := os.Stat(*primary)
			if mode == "remove-failure" || mode == "unreadable-worktree" {
				if pathError != nil {
					t.Fatal("unsafe cleanup removed retained worktree", pathError)
				}
				if mode == "remove-failure" {
					if status := workflowFixtureGit(t, *primary, "status", "--porcelain"); status != "" {
						t.Fatal("leftover was not committed before failed removal", status)
					}
				}
			} else {
				if !os.IsNotExist(pathError) {
					t.Fatal("completed owned worktree remains", pathError)
				}
				if _, e := os.Stat(filepath.Dir(*primary)); !os.IsNotExist(e) {
					t.Fatal("empty run directory remains", e)
				}
			}
			refs := workflowFixtureGit(t, root, "for-each-ref", "--format=%(refname)", "refs/heads/"+branch)
			if mode == "empty-merged" {
				if refs != "" {
					t.Fatal("merged empty owned branch retained", refs)
				}
			} else if refs == "" {
				t.Fatal("unpublished or failed-cleanup branch lost")
			}
			if mode == "dirty-unpushed" || mode == "stale-origin" || mode == "remove-failure" {
				if content := workflowFixtureGit(t, root, "show", branch+":leftover.txt"); content != "preserve this work" {
					t.Fatal("uncommitted work was lost", content)
				}
			}
		})
	}
}

func TestWorkflowGitCleanupPrivateKeepsLiveAndReopenableSessions(t *testing.T) {
	s, store, repo, root := gitWorkflowFixture(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Reopen", "", "", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := store.CreateRun(ctx, wf.ID, "w", nil, strPtr("u"))
	if e != nil {
		t.Fatal(e)
	}
	entries := []RepoEntry{{Repo: repo.ID, RepoID: &repo.ID, Kind: "worktree", Name: root, Worktree: &root, Base: strPtr("main")}}
	primary, failures := s.o.Git.provision(ctx, run.ID, entries, s.o.DataDir)
	if primary == nil || len(failures) > 0 {
		t.Fatal(primary, failures)
	}
	sessions := sessionsrepo.New(store.db)
	row, e := sessions.Create(ctx, sessionsrepo.NewSession{WorkspaceID: "w", Kind: sessionmodel.Agent, Provider: "claude", Title: "private stored session", CWD: *primary, CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	nodes := []NodeRunState{{NodeID: "owned", Status: NodeSuccess, Sessions: []string{row.ID}}}
	if _, e := store.UpdateRun(ctx, run.ID, RunSuccess, nodes, nil, true); e != nil {
		t.Fatal(e)
	}
	s.reapGitRun(ctx, run.ID)
	if _, e := os.Stat(*primary); e != nil {
		t.Fatal("live session lost checkout", e)
	}
	if e := sessions.UpdateStatus(ctx, row.ID, sessionmodel.Reconnectable); e != nil {
		t.Fatal(e)
	}
	s.reapGitRun(ctx, run.ID)
	if _, e := os.Stat(*primary); e != nil {
		t.Fatal("reopenable session lost checkout", e)
	}
	old, _ := chronotime.Now().CheckedAdd(chronotime.DeltaFromDuration(-25 * time.Hour))
	if e := store.db.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "UPDATE workflow_runs SET finished_at=? WHERE id=?", old.RFC3339(), run.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	s.reapGitRun(ctx, run.ID)
	if _, e := os.Stat(*primary); !os.IsNotExist(e) {
		t.Fatal("expired suspended session retained checkout", e)
	}
}
