package gitservice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The fixture has original file capabilities, never PID-derived signal rights.
// A private directory is removed only after the LocalGit owner and the sole
// descendant writer are retired. On unproved cleanup it is retained for review.
type ownedTimeoutFixture struct {
	base, control, leaderTerm string
	baseInfo, controlInfo     os.FileInfo
	observation               int
	release                   *os.File
	releaseSent               bool
	git                       *LocalGit
	exited                    bool
	ready                     string
}

func newOwnedTimeoutFixture(t *testing.T, lifecycle context.Context) *ownedTimeoutFixture {
	t.Helper()
	base, err := os.MkdirTemp("", "otto-git-timeout-owned-")
	if err != nil {
		t.Fatal(err)
	}
	f := &ownedTimeoutFixture{base: base, observation: -1}
	t.Cleanup(func() { f.close(t) })
	f.baseInfo, err = os.Lstat(base)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "repo")
	if err = os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	// Retain the original hermetic repository seeds.
	fixtureGit(t, root, "init", "-b", "main")
	fixtureGit(t, root, "config", "user.name", "Fixture")
	fixtureGit(t, root, "config", "user.email", "fixture@example.invalid")
	observed := filepath.Join(base, "observed.fifo")
	f.control = filepath.Join(base, "release.fifo")
	for _, path := range []string{observed, f.control} {
		if err = syscall.Mkfifo(path, 0600); err != nil {
			t.Fatal(err)
		}
	}
	f.controlInfo, err = os.Lstat(f.control)
	if err != nil {
		t.Fatal(err)
	}
	f.observation, err = syscall.Open(observed, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.leaderTerm = filepath.Join(base, "leader-term")
	shim := filepath.Join(base, "git-fixture")
	body := `#!/bin/sh
trap 'printf "term\n" >"$OTTO_FIXTURE_LEADER"; exit 0' TERM
` + forkObservedTimeoutWriter + "wait\n"
	if err = os.WriteFile(shim, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	// The local budget is a fixture startup watchdog. The write lifecycle
	// supplies the deadline once both the leader trap and writer are ready.
	f.git = New(root, Options{GitBinary: shim, LocalTimeout: 10 * time.Second, Lifecycle: lifecycle, Environment: []string{
		"OTTO_FIXTURE_OBSERVED=" + observed,
		"OTTO_FIXTURE_CONTROL=" + f.control,
		"OTTO_FIXTURE_LEADER=" + f.leaderTerm,
	}})
	return f
}

// Open the writer before the fork. After the original Git owner joins, EOF
// proves retirement even if the descendant never ran far enough to send ready.
// The descendant has no command that reopens this writer.
const forkObservedTimeoutWriter = `exec 3>"$OTTO_FIXTURE_OBSERVED" || exit 125
(trap '' TERM; printf 'ready\n' >&3; IFS= read -r released <"$OTTO_FIXTURE_CONTROL") >/dev/null 2>&1 &
exec 3>&-
`

func (f *ownedTimeoutFixture) readReady() (bool, error) {
	var buffer [64]byte
	n, err := syscall.Read(f.observation, buffer[:])
	if n > 0 {
		f.ready += string(buffer[:n])
		if !strings.HasPrefix("ready\n", f.ready) {
			return false, fmt.Errorf("unexpected owned writer payload %q", f.ready)
		}
	}
	if err != nil && !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EINTR) {
		return false, err
	}
	return f.ready == "ready\n", nil
}

// This is retirement evidence only after the producer's original owner joins.
// Nonblocking EOF before a command starts is never sufficient for readiness.
func (f *ownedTimeoutFixture) readEOF(discardPending bool) (bool, error) {
	var buffer [64]byte
	n, err := syscall.Read(f.observation, buffer[:])
	if n > 0 && !discardPending {
		return false, fmt.Errorf("unexpected additional owned writer payload %q", buffer[:n])
	}
	if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINTR) {
		return false, nil
	}
	return n == 0 && err == nil, err
}

func (f *ownedTimeoutFixture) observeExit(discardPending bool) (bool, error) {
	deadline := time.Now().Add(3 * time.Second)
	for {
		eof, err := f.readEOF(discardPending)
		if eof || err != nil {
			return eof, err
		}
		if !time.Now().Before(deadline) {
			return false, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// releaseWriter retries only the original FIFO capability. Once opened and
// identity-checked, that same descriptor is retained through all later retries.
func (f *ownedTimeoutFixture) releaseWriter() error {
	if f.releaseSent || f.controlInfo == nil {
		return nil
	}
	if f.release == nil {
		fd, err := os.OpenFile(f.control, os.O_WRONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
		if err != nil {
			if errors.Is(err, syscall.ENXIO) {
				return nil // no reader is not proof: observation EOF still required
			}
			return err
		}
		info, err := fd.Stat()
		if err != nil || !os.SameFile(f.controlInfo, info) || info.Mode()&os.ModeNamedPipe == 0 {
			return errors.Join(fmt.Errorf("owned release FIFO identity changed: %v", err), fd.Close())
		}
		f.release = fd
	}
	n, err := f.release.Write([]byte("release\n"))
	if err == nil && n == len("release\n") {
		f.releaseSent = true
		return nil
	}
	if err == nil {
		err = fmt.Errorf("owned release FIFO short write: %d", n)
	}
	return err
}

func (f *ownedTimeoutFixture) close(t *testing.T) {
	t.Helper()
	if f.git != nil {
		f.git.Close() // join the original production owner before path release
	}
	var residueErr error
	reported := false
	for f.observation >= 0 && !f.exited {
		releaseErr := f.releaseWriter()
		ended, observeErr := f.observeExit(true) // each observation is bounded
		if ended && observeErr == nil {
			f.exited = true
		}
		if residueErr == nil {
			residueErr = errors.Join(releaseErr, observeErr)
		}
		if f.exited {
			break
		}
		if !reported {
			t.Errorf("owned timeout fixture cleanup unproved at %s; retaining original owner/FDs and retrying: release=%v observation=%v", f.base, releaseErr, observeErr)
			reported = true
		}
		// Keep this cleanup stack, original observer and any validated release
		// FD alive until positive EOF. No testmain return or replacement owner.
		time.Sleep(100 * time.Millisecond)
	}
	if f.release != nil {
		residueErr = errors.Join(residueErr, f.release.Close())
	}
	if f.observation >= 0 {
		residueErr = errors.Join(residueErr, syscall.Close(f.observation))
	}
	current, err := os.Lstat(f.base)
	if err != nil || f.baseInfo == nil || !os.SameFile(f.baseInfo, current) {
		residueErr = errors.Join(residueErr, fmt.Errorf("owned fixture directory identity changed: %v", err))
	}
	if residueErr != nil {
		if !reported {
			t.Errorf("retired timeout fixture residue retained at %s: %v", f.base, residueErr)
		}
		return // descendant proof is positive; only filesystem residue remains
	}
	if err = os.RemoveAll(f.base); err != nil && !reported {
		t.Error(err)
	}
}

func TestOwnedTimeoutFixtureRetiresWithoutReadiness(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  bool
	}{
		{name: "never_launched"},
		{name: "writer_exits_before_ready", run: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var base string
			t.Cleanup(func() {
				if _, err := os.Lstat(base); !os.IsNotExist(err) {
					t.Errorf("proven retired fixture directory remains: %v", err)
				}
			})
			fixture := newOwnedTimeoutFixture(t, context.Background())
			base = fixture.base
			if !tc.run {
				return
			}
			shim := filepath.Join(base, "early-exit")
			body := `#!/bin/sh
exec 3>"$OTTO_FIXTURE_OBSERVED" || exit 125
exit 0
`
			if err := os.WriteFile(shim, []byte(body), 0700); err != nil {
				t.Fatal(err)
			}
			fixture.git.options.GitBinary = shim
			if _, err := fixture.git.Run(context.Background(), []string{"fixture-early-exit"}); err != nil {
				t.Fatalf("early-exit fixture failed: %v", err)
			}
		})
	}
}
