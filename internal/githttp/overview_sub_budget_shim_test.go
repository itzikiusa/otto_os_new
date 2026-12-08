package githttp

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"otto/internal/gitservice"
	"path/filepath"
	"testing"
	"time"
)

func TestOverviewSubmoduleBudgetKeepsStatusFastAndPreservesOtherDTOs(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	if err := os.WriteFile(filepath.Join(f.root, "seed.txt"), []byte("seed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "seed.txt")
	fixtureGit(t, f.root, "commit", "-m", "base")
	fixtureGit(t, f.root, "tag", "-a", "v1.0.0", "-m", "tag")
	repo := register(t, f)

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(t.TempDir(), "git-slow-sub")
	script := fmt.Sprintf("#!/bin/sh\nfor a in \"$@\"; do\n  if [ \"$a\" = \"submodule\" ]; then exec sleep 2; fi\ndone\nexec %q \"$@\"\n", realGit)
	if err := os.WriteFile(shim, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	f.handler.o.LocalOptions.GitBinary = shim
	f.handler.overviewSubBudget = 150 * time.Millisecond

	start := time.Now()
	res := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/overview", "", "")
	elapsed := time.Since(start)
	if res.Code != 200 {
		t.Fatalf("overview=%d %s", res.Code, res.Body.String())
	}
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("overview stalled behind slow submodule: elapsed=%v", elapsed)
	}
	var ov struct {
		Status     gitservice.RepoStatus       `json:"status"`
		Refs       *gitservice.RefsResponse    `json:"refs"`
		Stashes    *[]gitservice.StashInfo     `json:"stashes"`
		Worktrees  *[]gitservice.WorktreeInfo  `json:"worktrees"`
		Submodules *[]gitservice.SubmoduleInfo `json:"submodules"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if ov.Status.Branch != "main" || ov.Refs == nil || len(ov.Refs.Tags) != 1 || ov.Stashes == nil || ov.Worktrees == nil {
		t.Fatalf("expected non-submodule DTOs intact under submodule timeout: %+v", ov)
	}
	if ov.Submodules != nil {
		t.Fatalf("expected timed-out submodules to degrade to null, got %+v", ov.Submodules)
	}
}
