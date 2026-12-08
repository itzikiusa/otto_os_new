package gitservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Source local.rs joins Git's own stdio/status and returns successful commits;
// it does not cancel a hook's redirected background work on normal completion.
func TestGitOwnedActualSuccessfulHookKeepsControlledBackgroundUntilRelease(t *testing.T) {
	fixture := newOwnedTimeoutFixture(t, context.Background())
	root := filepath.Join(fixture.base, "repo")
	fixture.git.options.GitBinary = "git"
	fixture.git.options.PersonInitiated = true
	fixture.git.options.LocalTimeout = 5 * time.Second
	fixture.git.options.Environment = append(fixture.git.options.Environment, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	hook := "#!/bin/sh\n" + forkObservedTimeoutWriter + "exit 0\n"
	if err := os.WriteFile(filepath.Join(root, ".git", "hooks", "pre-commit"), []byte(hook), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("source normal hook fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, root, "add", "file")
	sha, err := fixture.git.Commit(context.Background(), "controlled successful background hook", false)
	if err != nil || len(sha) != 40 {
		t.Fatalf("normal successful hook commit: %q %v", sha, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		ready, err := fixture.readReady()
		if err != nil {
			t.Fatalf("owned background readiness: %q %v", fixture.ready, err)
		}
		if ready {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatal("background writer never reported exact readiness")
		}
		time.Sleep(20 * time.Millisecond)
	}
	var buffer [64]byte
	n, readErr := syscall.Read(fixture.observation, buffer[:])
	if n > 0 || !errors.Is(readErr, syscall.EAGAIN) {
		t.Fatalf("normal completion killed/closed hook background writer: n=%d err=%v", n, readErr)
	}
	if err := fixture.releaseWriter(); err != nil {
		t.Fatal(err)
	}
	exited, err := fixture.observeExit(false)
	if err != nil || !exited {
		t.Fatalf("owned normal background release did not retire writer: %v", err)
	}
	fixture.exited = true
}
