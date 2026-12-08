package gitservice

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteTimeoutEscalatesEvenAfterDirectChildExited(t *testing.T) {
	t.Parallel()
	expired := make(chan struct{})
	lifecycle := fixtureDeadlineContext{Context: context.Background(), expired: expired}
	fixture := newOwnedTimeoutFixture(t, lifecycle)

	// A cancelled caller cannot prematurely cancel a lifecycle-owned write.
	request, cancelRequest := context.WithCancel(context.Background())
	cancelRequest()
	result := make(chan error, 1)
	go func() {
		_, err := fixture.git.Run(request, []string{"fixture-write"})
		result <- err
	}()

	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	startup := time.NewTimer(12 * time.Second)
	defer startup.Stop()
waitForWriter:
	for {
		ready, err := fixture.readReady()
		if err != nil {
			t.Fatalf("owned writer readiness: %v", err)
		}
		if ready {
			break waitForWriter
		}
		select {
		case err := <-result:
			t.Fatalf("write ended before the owned writer reported readiness: %v", err)
		case <-startup.C:
			t.Fatalf("TERM-ignoring descendant never established its owned writer: %q", fixture.ready)
		case <-tick.C:
		}
	}
	if ended, err := fixture.readEOF(false); err != nil || ended {
		t.Fatalf("ready descendant did not retain its observed writer: ended=%v err=%v", ended, err)
	}
	select {
	case err := <-result:
		t.Fatalf("write ended before the lifecycle deadline: %v", err)
	default:
	}
	close(expired)
	if err := <-result; err == nil || !strings.Contains(err.Error(), context.DeadlineExceeded.Error()) {
		t.Fatalf("write lifecycle deadline was hidden: %v", err)
	}
	terminated, markerErr := os.ReadFile(fixture.leaderTerm)
	if markerErr != nil || string(terminated) != "term\n" {
		t.Fatalf("direct child did not execute its TERM exit: %q %v", terminated, markerErr)
	}
	if exited, err := fixture.observeExit(false); err != nil || !exited {
		t.Fatalf("timeout left a helper alive after the direct child exited: exited=%v err=%v", exited, err)
	}
	fixture.exited = true
}

func TestLogUntilStopsOneStreamingProcessAtTarget(t *testing.T) {
	t.Parallel()
	_, root := fixture(t)
	shim := filepath.Join(t.TempDir(), "git-fixture")
	record := "abcdef012345678901234567890123456789012345\x1fabcdef0\x1fFixture\x1f2026-01-01T00:00:00Z\x1fsubject\x1f\x1fHEAD -> main\x1e\n"
	body := "#!/bin/sh\nprintf '" + record + "'\nsleep 30\n"
	if err := os.WriteFile(shim, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	git := New(root, Options{GitBinary: shim, LocalTimeout: 2 * time.Second})
	defer git.Close()
	result, err := git.Log(context.Background(), LogOptions{Limit: 1, Until: ptr("abcd")})
	if err != nil || len(result) != 1 {
		t.Fatalf("streaming stop=%+v %v", result, err)
	}
}

// fixtureDeadlineContext triggers DeadlineExceeded at a witnessed fixture
// boundary while leaving the production command owner in charge of retirement.
type fixtureDeadlineContext struct {
	context.Context
	expired <-chan struct{}
}

func (c fixtureDeadlineContext) Done() <-chan struct{} { return c.expired }
func (c fixtureDeadlineContext) Err() error {
	select {
	case <-c.expired:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func TestReadDeadlineSignalsTermBeforeEscalating(t *testing.T) {
	t.Parallel()
	_, root := fixture(t)
	dir := t.TempDir()
	ready := filepath.Join(dir, "trap-ready")
	marker := filepath.Join(dir, "term")
	shim := filepath.Join(dir, "git-fixture")
	script := `#!/bin/sh
trap 'printf "term\n" > "$OTTO_TEST_TERM"; exit 0' TERM
: > "$OTTO_TEST_TRAP_READY" || exit 125
sleep 30
`
	if err := os.WriteFile(shim, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	// The stock local budget bounds startup and remains longer than the
	// caller deadline armed by the fixture.
	git := New(root, Options{GitBinary: shim, LocalTimeout: 10 * time.Second,
		Environment: []string{"OTTO_TEST_TERM=" + marker, "OTTO_TEST_TRAP_READY=" + ready}})
	defer git.Close()
	expired := make(chan struct{})
	request := fixtureDeadlineContext{Context: context.Background(), expired: expired}
	result := make(chan error, 1)
	go func() {
		_, err := git.RunRead(request, []string{"status"})
		result <- err
	}()

	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
waitingForTrap:
	for {
		select {
		case err := <-result:
			t.Fatalf("read finished before TERM trap readiness: %v", err)
		case <-tick.C:
			if _, err := os.Stat(ready); err == nil {
				break waitingForTrap
			} else if !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
	}
	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	select {
	case err := <-result:
		t.Fatalf("read finished before the armed deadline: %v", err)
	case <-timer.C:
		close(expired)
	}
	if err := <-result; err == nil || !strings.Contains(err.Error(), context.DeadlineExceeded.Error()) {
		t.Fatalf("read deadline was hidden: %v", err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "term\n" {
		t.Fatalf("read deadline skipped git's TERM cleanup: %q %v", got, err)
	}
}
