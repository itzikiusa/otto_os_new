//go:build automation_goal_capture && (darwin || linux) && !otto_git_plugin_only

package automation

import (
	"context"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func goalCaptureFixture(t *testing.T) (string, *gitservice.LocalGit) {
	t.Helper()
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")
	git := gitservice.New(dir, gitservice.Options{Lifecycle: context.Background()})
	t.Cleanup(git.Close)
	_, e := git.Run(context.Background(), []string{"init", "-q"})
	must(t, e)
	return dir, git
}
func TestGoalCaptureRuntimeSourceStagedAndUntrackedWithoutCommits(t *testing.T) {
	dir, git := goalCaptureFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	must(t, os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("staged\n"), 0600))
	_, e := git.Run(ctx, []string{"add", "tracked.txt"})
	must(t, e)
	must(t, os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("new evidence\n"), 0600))
	diff, e := CaptureGoalWork(ctx, dir, nil)
	must(t, e)
	if !strings.Contains(diff, "+staged") || !strings.Contains(diff, "+new evidence") {
		t.Fatal(diff)
	}
	if _, e = os.Stat(filepath.Join(dir, "untracked.txt")); e != nil {
		t.Fatal(e)
	}
}
func TestGoalCaptureRuntimeSourceCleanFiltersNeverRun(t *testing.T) {
	dir, git := goalCaptureFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, args := range [][]string{{"config", "user.name", "Private Fixture"}, {"config", "user.email", "fixture@example.invalid"}} {
		_, e := git.Run(ctx, args)
		must(t, e)
	}
	must(t, os.WriteFile(filepath.Join(dir, "f.txt"), []byte("hi\n"), 0600))
	_, e := git.Run(ctx, []string{"add", "f.txt"})
	must(t, e)
	_, e = git.Run(ctx, []string{"commit", "-qm", "private base"})
	must(t, e)
	marker := filepath.Join(dir, "filter-ran")
	script := filepath.Join(dir, "private-filter.sh")
	must(t, os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+marker+"'\ncat\n"), 0700))
	_, e = git.Run(ctx, []string{"config", "filter.secret.clean", script})
	must(t, e)
	must(t, os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("* filter=secret\n"), 0600))
	must(t, os.MkdirAll(filepath.Join(dir, ".git", "info"), 0700))
	must(t, os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("* filter=secret\n"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, "f.txt"), []byte("secret\n"), 0600))
	diff, e := CaptureGoalWork(ctx, dir, nil)
	must(t, e)
	if _, e = os.Stat(marker); !os.IsNotExist(e) {
		t.Fatal("private clean filter executed", e)
	}
	if !strings.Contains(diff, "\n+secret\n") {
		t.Fatal(diff)
	}
}
func TestGoalCaptureRuntimeSourceSkipsFIFOAndRepoFSMonitor(t *testing.T) {
	dir, git := goalCaptureFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	marker := filepath.Join(dir, "fsmonitor-ran")
	hook := filepath.Join(dir, "private-fsmonitor.sh")
	must(t, os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0700))
	_, e := git.Run(ctx, []string{"config", "core.fsmonitor", hook})
	must(t, e)
	must(t, syscall.Mkfifo(filepath.Join(dir, "pipe"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, "note.txt"), []byte("evidence\n"), 0600))
	diff, e := CaptureGoalWork(ctx, dir, nil)
	must(t, e)
	if !strings.Contains(diff, "+evidence") {
		t.Fatal(diff)
	}
	if _, e = os.Stat(marker); !os.IsNotExist(e) {
		t.Fatal("private fsmonitor executed", e)
	}
}
func TestGoalCaptureRuntimeTruncatedFilterMetadataRefusesIncompleteSafetyProof(t *testing.T) {
	dir, git := goalCaptureFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	marker := filepath.Join(dir, "late-filter-ran")
	hook := filepath.Join(dir, "private-late-filter.sh")
	must(t, os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+marker+"'\ncat\n"), 0700))
	cfg := filepath.Join(dir, ".git", "config")
	f, e := os.OpenFile(cfg, os.O_APPEND|os.O_WRONLY, 0600)
	must(t, e)
	_, e = f.WriteString("\n[filter \"early\"]\n clean = " + strings.Repeat("x", goalCaptureCap) + "\n[filter \"late\"]\n clean = " + hook + "\n")
	must(t, e)
	must(t, f.Close())
	must(t, os.MkdirAll(filepath.Join(dir, ".git", "info"), 0700))
	must(t, os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("* filter=late\n"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, "note.txt"), []byte("private evidence\n"), 0600))
	_, e = CaptureGoalWork(ctx, dir, nil)
	if e == nil || !strings.Contains(e.Error(), "filter configuration exceeds 8 MiB") {
		t.Fatal("truncated filter list accepted as complete", e)
	}
	if _, e = os.Stat(marker); !os.IsNotExist(e) {
		t.Fatal("omitted private filter executed", e)
	}
	// Keep git live through the guarded read; it is a real selected repository.
	_ = git
}
