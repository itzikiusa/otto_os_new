package githttp

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWorktreeHTTPForcedRemovalRejectsFreshUnknownStatus(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	if err := os.WriteFile(filepath.Join(f.root, "base"), []byte("base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "base")
	fixtureGit(t, f.root, "commit", "-m", "base")
	path := filepath.Join(t.TempDir(), "linked")
	fixtureGit(t, f.root, "worktree", "add", "-b", "agent", path, "main")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(t.TempDir(), "git-fixture")
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = status ]; then exit 1; fi\nexec %q \"$@\"\n", realGit)
	if err := os.WriteFile(shim, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	f.handler.o.LocalOptions.GitBinary = shim
	body, _ := json.Marshal(map[string]any{"path": path, "force": true})
	response := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/worktrees/remove", string(body), "")
	if response.Code != 409 {
		t.Fatalf("remove=%d %s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		t.Fatal("unknown status deleted worktree")
	}
	fixtureGit(t, f.root, "show-ref", "--verify", "refs/heads/agent")
}
func TestWorktreeHTTPRemovalKeepsBranchAndNeverRemovesMain(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	if err := os.WriteFile(filepath.Join(f.root, "base"), []byte("base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "base")
	fixtureGit(t, f.root, "commit", "-m", "base")
	path := filepath.Join(t.TempDir(), "linked")
	fixtureGit(t, f.root, "worktree", "add", "-b", "agent", path, "main")
	body, _ := json.Marshal(map[string]any{"path": f.root, "force": true})
	response := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/worktrees/remove", string(body), "")
	if response.Code != 400 {
		t.Fatalf("mainremove=%d %s", response.Code, response.Body.String())
	}
	body, _ = json.Marshal(map[string]any{"path": path})
	response = request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/worktrees/remove", string(body), "")
	if response.Code != 200 {
		t.Fatalf("remove=%d %s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("worktree still exists")
	}
	fixtureGit(t, f.root, "show-ref", "--verify", "refs/heads/agent")
}
