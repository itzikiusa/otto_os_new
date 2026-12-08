//go:build (darwin || linux) && cgo && !otto_git_plugin_only

package workflows

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/gitcmd"
	"otto/internal/gitservice"
	"otto/internal/secrets"
	"path/filepath"
	"strings"
	"testing"
)

func workflowFixtureGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	if os.Getenv("OTTO_WORKFLOW_GIT_NATIVE") != "1" {
		t.Fatal("private Git fixture called without root gate")
	}
	c := gitcmd.HardenedStdCommand(args...)
	gitcmd.TestHermetic(c)
	c.Dir = root
	c.Env = append(c.Env, "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid", "GIT_CONFIG_NOSYSTEM=1")
	out, e := c.CombinedOutput()
	if e != nil {
		t.Fatalf("private git %v: %v: %s", args, e, out)
	}
	return strings.TrimSpace(string(out))
}
func gitWorkflowFixture(t *testing.T) (*Service, *Store, gitservice.Repo, string) {
	t.Helper()
	if os.Getenv("OTTO_WORKFLOW_GIT_NATIVE") != "1" {
		t.Skip("coordinator-only disposable Git repository and actual managed PTY")
	}
	s, store, _, _ := managedWorkflowFixture(t, "claude", "private-pr-draft")
	root := t.TempDir()
	workflowFixtureGit(t, root, "init", "-b", "main")
	workflowFixtureGit(t, root, "config", "user.name", "Fixture")
	workflowFixtureGit(t, root, "config", "user.email", "fixture@example.invalid")
	if e := os.WriteFile(filepath.Join(root, "seed"), []byte("first\n"), 0600); e != nil {
		t.Fatal(e)
	}
	workflowFixtureGit(t, root, "add", "seed")
	workflowFixtureGit(t, root, "commit", "-m", "init")
	git := gitservice.NewStore(store.db)
	repo, e := git.CreateRepo(context.Background(), gitservice.NewRepo{WorkspaceID: "w", Name: "private", Path: root})
	if e != nil {
		t.Fatal(e)
	}
	s.Close()
	o := s.o
	o.Git = &WorkflowGitHost{Store: git, Options: gitservice.Options{Environment: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}}, ProviderContext: gitservice.ProviderContextOptions{Store: git, Secrets: secrets.NewFileStore(t.TempDir()), RefreshRemote: func(ctx context.Context, r gitservice.Repo) (gitservice.Repo, error) {
		local := gitservice.New(r.Path, gitservice.Options{})
		defer local.Close()
		remote := local.RemoteURL(ctx)
		return gitservice.RefreshRepoRemote(ctx, git, r, remote)
	}, CanEditWorkspace: func(ctx context.Context, a auth.Context, w string) error {
		return access.NewRoleChecker(store.db).Check(ctx, a.EffectiveUser, w, auth.Editor)
	}}}
	s, e = NewService(o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	return s, store, repo, root
}
func runGitWorkflow(t *testing.T, s *Service, store *Store, repo gitservice.Repo, wt, provider string) WorkflowRun {
	t.Helper()
	params := encodeRaw(map[string]any{"repo_id": repo.ID, "base": "main", "provider": provider, "open": false})
	wf, e := store.Create(context.Background(), "w", "Private Git", "", "", Graph{Nodes: []Node{{ID: "pr", Kind: "git_pr", Params: params}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: encodeRaw(map[string]any{"repo_id": repo.ID, "worktree": wt})})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	return got
}
func TestWorkflowGitPRPrivateMainCheckoutAndAliasRemainUntouched(t *testing.T) {
	for _, alias := range []bool{false, true} {
		t.Run(map[bool]string{false: "main", true: "symlink"}[alias], func(t *testing.T) {
			s, store, repo, root := gitWorkflowFixture(t)
			head := workflowFixtureGit(t, root, "rev-parse", "HEAD")
			if e := os.WriteFile(filepath.Join(root, "wip.txt"), []byte("uncommitted work\n"), 0600); e != nil {
				t.Fatal(e)
			}
			wt := root
			if alias {
				wt = filepath.Join(t.TempDir(), "alias")
				if e := os.Symlink(root, wt); e != nil {
					t.Fatal(e)
				}
			}
			got := runGitWorkflow(t, s, store, repo, wt, "unknown-private-provider")
			if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "nothing to PR") {
				t.Fatal(got)
			}
			if now := workflowFixtureGit(t, root, "rev-parse", "HEAD"); now != head {
				t.Fatal("main checkout committed", now, head)
			}
			b, e := os.ReadFile(filepath.Join(root, "wip.txt"))
			if e != nil || string(b) != "uncommitted work\n" {
				t.Fatal(string(b), e)
			}
			if status := workflowFixtureGit(t, root, "status", "--porcelain", "--", "wip.txt"); status != "?? wip.txt" {
				t.Fatal(status)
			}
		})
	}
}
func TestWorkflowGitPRPrivateDedicatedWorktreeCommitsBeforeDraftFailure(t *testing.T) {
	s, store, repo, root := gitWorkflowFixture(t)
	head := workflowFixtureGit(t, root, "rev-parse", "HEAD")
	wt := filepath.Join(t.TempDir(), "owned")
	workflowFixtureGit(t, root, "worktree", "add", "-b", "feature-private", wt, "main")
	if e := os.WriteFile(filepath.Join(wt, "new-file"), []byte("owned work\n"), 0600); e != nil {
		t.Fatal(e)
	}
	got := runGitWorkflow(t, s, store, repo, wt, "unknown-private-provider")
	if got.Status != RunError || !strings.Contains(strings.Join(got.Nodes[0].Logs, "\n"), "committed leftover worktree changes") {
		t.Fatal(got)
	}
	if now := workflowFixtureGit(t, root, "rev-parse", "HEAD"); now != head {
		t.Fatal("main HEAD changed")
	}
	if n := workflowFixtureGit(t, wt, "rev-list", "--count", "main..HEAD"); n != "1" {
		t.Fatal(n)
	}
	if status := workflowFixtureGit(t, wt, "status", "--porcelain"); status != "" {
		t.Fatal(status)
	}
	if subject := workflowFixtureGit(t, wt, "log", "-1", "--format=%s"); !strings.HasPrefix(subject, "chore: commit workflow changes") {
		t.Fatal(subject)
	}
}
func TestWorkflowGitPRPrivateActualDraftHasSourceOutputAndStopsSession(t *testing.T) {
	s, store, repo, root := gitWorkflowFixture(t)
	wt := filepath.Join(t.TempDir(), "owned")
	workflowFixtureGit(t, root, "worktree", "add", "-b", "ABC-7-private", wt, "main")
	if e := os.WriteFile(filepath.Join(wt, "new-file"), []byte("owned work\n"), 0600); e != nil {
		t.Fatal(e)
	}
	got := runGitWorkflow(t, s, store, repo, wt, "claude")
	if got.Status != RunSuccess || len(got.Nodes[0].Sessions) != 1 {
		t.Fatal(got)
	}
	var output struct {
		Title, Description string
		Opened             bool
		OpenedCount        uint64            `json:"opened_count"`
		PRs                []json.RawMessage `json:"prs"`
	}
	if e := json.Unmarshal(got.Nodes[0].Output, &output); e != nil || output.Title != "ABC-7 Private pull request" || output.Description != "Actual private PTY draft" || output.Opened || output.OpenedCount != 0 || len(output.PRs) != 1 {
		t.Fatal(string(got.Nodes[0].Output), e)
	}
	if s.o.Agents.Manager.LiveCount() != 0 {
		t.Fatal("draft session remained live")
	}
}
