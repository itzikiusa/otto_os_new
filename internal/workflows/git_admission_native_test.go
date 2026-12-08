//go:build (darwin || linux) && cgo && !otto_git_plugin_only

package workflows

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowGitAdmissionPrivateResolutionIsolationAndFailure(t *testing.T) {
	s, _, repo, root := gitWorkflowFixture(t)
	ctx := context.Background()
	h := s.o.Git
	head := workflowFixtureGit(t, root, "rev-parse", "HEAD")
	if e := os.WriteFile(filepath.Join(root, "wip.txt"), []byte("main user work\n"), 0600); e != nil {
		t.Fatal(e)
	}
	entries := h.resolveEntries(ctx, "w", []RepoEntry{{Repo: repo.ID, Kind: "worktree", Name: root, Source: strPtr("main")}, {Repo: repo.ID, Kind: "branch", Name: "missing-private-branch"}}, nil, s.o.Agents.Home)
	if len(entries) != 2 || entries[0].Error != nil || entries[0].RepoID == nil || *entries[0].RepoID != repo.ID || entries[0].Base == nil || *entries[0].Base != "main" || entries[1].Error == nil || !strings.Contains(*entries[1].Error, "not checked out anywhere") {
		t.Fatal(entries)
	}
	primary, failures := h.provision(ctx, "private-run", entries, s.o.DataDir)
	if primary == nil || len(failures) != 0 || entries[0].Worktree == nil || *entries[0].Worktree != *primary || !strings.HasPrefix(*primary, filepath.Join(s.o.DataDir, "workflow-runs", "private-run")) {
		t.Fatal(primary, failures, entries)
	}
	if branch := workflowFixtureGit(t, *primary, "branch", "--show-current"); branch != "otto-wf/private-run" {
		t.Fatal(branch)
	}
	if now := workflowFixtureGit(t, root, "rev-parse", "HEAD"); now != head {
		t.Fatal("isolation changed main HEAD")
	}
	if status := workflowFixtureGit(t, root, "status", "--porcelain", "--", "wip.txt"); status != "?? wip.txt" {
		t.Fatal(status)
	}
	missing := []RepoEntry{{Repo: repo.ID, RepoID: &repo.ID, Kind: "worktree", Name: root, Worktree: &root, Base: strPtr("missing-private-base")}}
	first, failures := h.provision(ctx, "failed-run", missing, s.o.DataDir)
	if first != nil || len(failures) != 1 || !strings.Contains(failures[0], "was not found") {
		t.Fatal(first, failures)
	}
	if _, e := os.Stat(filepath.Join(s.o.DataDir, "workflow-runs", "failed-run")); !os.IsNotExist(e) {
		t.Fatal("unresolvable base created worktree", e)
	}
}

func TestWorkflowGitAdmissionPrivateDriverNormalizesWithoutOverwritingRequest(t *testing.T) {
	s, store, repo, root := gitWorkflowFixture(t)
	ctx := context.Background()
	head := workflowFixtureGit(t, root, "rev-parse", "HEAD")
	if e := os.WriteFile(filepath.Join(root, "wip.txt"), []byte("user work\n"), 0600); e != nil {
		t.Fatal(e)
	}
	input := encodeRaw(map[string]any{"base": "main", "repos": []any{map[string]any{"repo": repo.ID, "type": "worktree", "name": root}}})
	wf, e := store.Create(ctx, "w", "Private isolation", "", "", Graph{Nodes: []Node{{ID: "start", Kind: "manual_trigger"}, {ID: "out", Kind: "log"}}, Edges: []Edge{{ID: "edge", Source: "start", Target: "out"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: input})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess || len(got.Nodes) != 2 {
		t.Fatal(got)
	}
	derived := bindingFields(got.Nodes[1].Output)
	cwd, ok := stringSpec(derived, "working_directory")
	if !ok || !strings.HasPrefix(cwd, filepath.Join(s.o.DataDir, "workflow-runs", r.ID)) {
		t.Fatal("driver failed to use isolated input", string(got.Nodes[1].Output))
	}
	if string(got.Input) != string(input) {
		t.Fatal("persisted request rewritten", string(got.Input), string(input))
	}
	if now := workflowFixtureGit(t, root, "rev-parse", "HEAD"); now != head {
		t.Fatal("isolation modified main HEAD")
	}
	if status := workflowFixtureGit(t, root, "status", "--porcelain", "--", "wip.txt"); status != "?? wip.txt" {
		t.Fatal(status)
	}
	if _, e := os.Stat(filepath.Join(s.o.DataDir, "workflow-runs", r.ID)); !os.IsNotExist(e) {
		t.Fatal("completed empty owned worktree retained", e)
	}
}
