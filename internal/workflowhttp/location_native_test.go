package workflowhttp

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/gitcmd"
	"otto/internal/gitservice"
	"path/filepath"
	"testing"
	"time"
)

// Coordinator-only opt-in: all Git writes and reads stay inside this fixture.
// Ordinary worker package tests skip this test before constructing any command.
func TestActualLinkedWorktreeLocationPreflight(t *testing.T) {
	if os.Getenv("OTTO_WORKFLOW_GIT_NATIVE") != "1" {
		t.Skip("coordinator-owned actual private Git fixture")
	}
	f := setup(t)
	root := t.TempDir()
	home := filepath.Join(root, "home")
	main := filepath.Join(root, "main")
	linked := filepath.Join(root, "linked")
	if e := os.MkdirAll(home, 0700); e != nil {
		t.Fatal(e)
	}
	env := []string{"HOME=" + home, "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=file", "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid"}
	run := func(args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := gitcmd.HardenedCommand(ctx, args...)
		cmd.Env = append(os.Environ(), env...)
		gitcmd.Harden(cmd)
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("private Git %v: %v %s", args, e, out)
		}
	}
	run("init", main)
	run("-C", main, "commit", "--allow-empty", "-m", "private fixture")
	run("-C", main, "worktree", "add", "-b", "private-linked", linked)
	ctx := context.Background()
	other, e := f.o.Workspaces.Create(ctx, "other", t.TempDir(), f.other.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: other.ID, Name: "main", Path: main}); e != nil {
		t.Fatal(e)
	}
	f.gitOpts = gitservice.Options{Environment: env}
	f.o.Home = &home
	h, e := New(f.o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	ws, e := f.o.Workspaces.Get(ctx, f.ws)
	if e != nil {
		t.Fatal(e)
	}
	check := func(path string, allow bool) error {
		raw, _ := json.Marshal(map[string]string{"working_directory": path})
		return h.location(ctx, ws, raw, allow)
	}
	if e = check(linked, false); e != nil {
		t.Fatal("actual linked worktree not recognized", e)
	}
	child := filepath.Join(linked, "existing-child")
	if e = os.Mkdir(child, 0700); e != nil {
		t.Fatal(e)
	}
	if e = check(child, false); e != nil {
		t.Fatal("linked existing descendant rejected", e)
	}
	// Existing unrelated directories are accepted only by root-human manual policy.
	outside := filepath.Join(root, "outside")
	if e = os.Mkdir(outside, 0700); e != nil {
		t.Fatal(e)
	}
	if e = check(outside, false); e == nil {
		t.Fatal("unregistered nonhuman location accepted")
	}
	if e = check(outside, true); e != nil {
		t.Fatal("root-human existing directory exception", e)
	}
	alias := filepath.Join(root, "alias")
	if e = os.Symlink(outside, alias); e != nil {
		t.Fatal(e)
	}
	if e = check(alias, false); e == nil {
		t.Fatal("symlink widened registration authority")
	}
	if e = check(filepath.Join(root, "missing"), true); e == nil {
		t.Fatal("missing outside host directory accepted")
	}
}
