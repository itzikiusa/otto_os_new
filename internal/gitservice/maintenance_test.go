package gitservice

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCommitGraphSeedOneFlightAndExistingGraphNeedsNoMoreCommand(t *testing.T) {
	_, root := fixture(t)
	fixtureGit(t, root, "commit", "--allow-empty", "-m", "base")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	count := filepath.Join(t.TempDir(), "calls")
	shim := filepath.Join(t.TempDir(), "git-fixture")
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = commit-graph ]; then echo seed >> %q; sleep .1; fi\nexec %q \"$@\"\n", count, real)
	if err := os.WriteFile(shim, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	g := New(root, Options{GitBinary: shim, Environment: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}})
	defer g.Close()
	g.SeedCommitGraph()
	g.SeedCommitGraph()
	g.SeedCommitGraph()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(root, ".git", "objects", "info", "commit-graphs")); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	g.SeedCommitGraph()
	data, err := os.ReadFile(count)
	if err != nil || strings.Count(string(data), "seed") != 1 {
		t.Fatalf("calls=%s err=%v", data, err)
	}
	if _, err := g.Log(context.Background(), LogOptions{All: true}); err != nil {
		t.Fatal(err)
	}
}

func TestLargeIndexAccelerationRequiresExplicitOptInAndNoConfiguredMonitor(t *testing.T) {
	g, root := fixture(t)
	index := filepath.Join(root, ".git", "index")
	file, err := os.OpenFile(index, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err = file.Truncate((6 << 20) + 1); err != nil {
		t.Fatal(err)
	}
	file.Close()
	t.Setenv("OTTO_GIT_FSMONITOR", "")
	if g.largeIndexAcceleration(context.Background()) {
		t.Fatal("default unexpectedly enabled")
	}
	t.Setenv("OTTO_GIT_FSMONITOR", "1")
	if !g.largeIndexAcceleration(context.Background()) {
		t.Fatal("modern Git acceleration not available")
	}
	config := filepath.Join(root, ".git", "config")
	data, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(config, append(data, []byte("\n# existing FSMONITOR hook must remain authoritative\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	if g.largeIndexAcceleration(context.Background()) {
		t.Fatal("configured monitor overridden")
	}
}
