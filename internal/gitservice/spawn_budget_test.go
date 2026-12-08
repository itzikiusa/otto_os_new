package gitservice

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceForegroundSpawnBudgetsPerAction(t *testing.T) {
	_, root := fixture(t)
	writeFixture(t, root, "a.txt", "one\n")
	fixtureGit(t, root, "add", "a.txt")
	fixtureGit(t, root, "commit", "-m", "one")
	parent := t.TempDir()
	fixtureGit(t, parent, "init", "--bare", "-b", "main", "remote.git")
	fixtureGit(t, root, "remote", "add", "origin", filepath.Join(parent, "remote.git"))
	fixtureGit(t, root, "push", "-u", "origin", "main")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	counter := filepath.Join(t.TempDir(), "spawns")
	shim := filepath.Join(t.TempDir(), "git-shim")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %q\nexec %q \"$@\"\n", counter, real)
	if err := os.WriteFile(shim, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	git := New(root, Options{GitBinary: shim, Environment: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}})
	defer git.Close()
	take := func() []string {
		data, _ := os.ReadFile(counter)
		os.WriteFile(counter, nil, 0600)
		fg := []string{}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if line != "" && !strings.HasPrefix(line, "commit-graph ") {
				fg = append(fg, line)
			}
		}
		return fg
	}
	ctx := context.Background()
	writeFixture(t, root, "b.txt", "new\n")
	if _, err := git.Status(ctx); err != nil {
		t.Fatal(err)
	}
	if calls := take(); len(calls) != 1 {
		t.Fatalf("status=1: %v", calls)
	}
	if err := git.Stage(ctx, []string{"b.txt"}); err != nil {
		t.Fatal(err)
	}
	if calls := take(); len(calls) > 2 {
		t.Fatalf("stage<=2: %v", calls)
	}
	if _, err := git.Log(ctx, LogOptions{Limit: 50, All: true}); err != nil {
		t.Fatal(err)
	}
	if calls := take(); len(calls) != 1 {
		t.Fatalf("graph page=1: %v", calls)
	}
	if _, err := git.Blame(ctx, "a.txt", "HEAD"); err != nil {
		t.Fatal(err)
	}
	if calls := take(); len(calls) != 1 {
		t.Fatalf("blame=1: %v", calls)
	}
	if _, err := git.Refs(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if calls := take(); len(calls) > 8 {
		t.Fatalf("cold refs<=8: %v", calls)
	}
	if _, err := git.Refs(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if calls := take(); len(calls) > 6 {
		t.Fatalf("warm refs<=6: %v", calls)
	}
	if _, err := git.Fetch(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if calls := take(); len(calls) > 2 {
		t.Fatalf("fetch<=2: %v", calls)
	}
}
