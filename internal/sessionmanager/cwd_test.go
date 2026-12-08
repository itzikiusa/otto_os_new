package sessionmanager

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/core"
	"otto/internal/gitcmd"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

func TestAgentCWDAllowsWorkspaceOwnRegisteredRepoAndSameGitWorktreeOnly(t *testing.T) {
	m, repo, _, ws := fixture(t)
	ctx := context.Background()
	own, registered, outside := t.TempDir(), t.TempDir(), t.TempDir()
	child := filepath.Join(ws.RootPath, "child")
	if e := os.MkdirAll(child, 0700); e != nil {
		t.Fatal(e)
	}
	caller, e := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "fixture", Title: "Caller", CWD: own, CreatedBy: "owner", Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := gitcmd.HardenedCommand(ctx, args...)
		gitcmd.TestHermetic(cmd)
		cmd.Dir = dir
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("git %v: %s %v", args, out, e)
		}
	}
	// dev/go places temp fixtures under the rewrite checkout. Give every
	// authorized base its own repository so an unrelated fixture cannot be
	// accepted through their inherited rewrite .git common directory.
	git(ws.RootPath, "init")
	git(own, "init")
	git(registered, "init")
	git(registered, "-c", "user.name=Fixture", "-c", "user.email=fixture@invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "fixture")
	linked := filepath.Join(t.TempDir(), "linked")
	git(registered, "worktree", "add", "--detach", linked)
	e = repo.Pool().WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('fixture-repo',?,'Fixture',?,'2026-01-01T00:00:00Z')", ws.ID, registered)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	for _, cwd := range []*string{nil, strPtr("  "), &ws.RootPath, &child, &own, &registered, &linked} {
		if e = m.CheckAgentCWD(ctx, ws, caller.ID, cwd); e != nil {
			t.Fatalf("allowed cwd %v: %v", cwd, e)
		}
	}
	relative := "relative"
	requireAuthorityError(t, m.CheckAgentCWD(ctx, ws, caller.ID, &relative), core.Forbidden, "an agent may only open sessions at an absolute folder")
	requireAuthorityError(t, m.CheckAgentCWD(ctx, ws, caller.ID, &outside), core.Forbidden, "an agent may only open sessions inside the workspace, its own folder, a repo registered in this workspace or a worktree of those (not "+outside+")")
	missing := filepath.Join(outside, "missing")
	requireAuthorityError(t, m.CheckAgentCWD(ctx, ws, caller.ID, &missing), core.Forbidden, "an agent may not open a session in "+missing)
	// Symlink spelling is judged by the real target, never its textual prefix.
	alias := filepath.Join(ws.RootPath, "outside-alias")
	if e = os.Symlink(outside, alias); e != nil {
		t.Fatal(e)
	}
	requireAuthorityError(t, m.CheckAgentCWD(ctx, ws, caller.ID, &alias), core.Forbidden, "an agent may only open sessions inside the workspace, its own folder, a repo registered in this workspace or a worktree of those (not "+alias+")")
}
func strPtr(s string) *string { return &s }
