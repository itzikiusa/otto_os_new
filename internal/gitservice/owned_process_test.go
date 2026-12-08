package gitservice

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

type gitOwnerFake struct {
	calls          []string
	exited, quiet  bool
	waits, reports int
}

func newGitOwnerFake() (*gitCommandOwner, *gitOwnerFake) {
	f := &gitOwnerFake{exited: true, quiet: true}
	o := &gitCommandOwner{control: newGitStopControl(context.Background())}
	o.observe = func() (bool, error) { f.calls = append(f.calls, "probe"); return f.exited, nil }
	o.quiet = func() (bool, error) { f.calls = append(f.calls, "quiet"); return f.quiet, nil }
	o.term = func() error { f.calls = append(f.calls, "TERM"); return nil }
	o.group = func() error { f.calls = append(f.calls, "KILL-group"); f.exited, f.quiet = true, true; return nil }
	o.direct = func() error { f.calls = append(f.calls, "KILL-direct"); f.exited = true; return nil }
	o.wait = func() (bool, error) { f.calls = append(f.calls, "Wait"); f.waits++; return true, nil }
	o.immediate = func() bool { return o.control.force.Load() }
	o.drain = func(context.Context) error { f.calls = append(f.calls, "drain"); return nil }
	o.fence = func() { f.calls = append(f.calls, "fence") }
	o.grace = func(delay time.Duration) {
		if delay != 2*time.Second {
			panic("source grace changed")
		}
		f.calls = append(f.calls, "grace2s")
	}
	o.retry = func() { f.calls = append(f.calls, "retry") }
	o.report = func(error) { f.reports++ }
	return o, f
}
func callIndex(calls []string, name string) int {
	for i, x := range calls {
		if x == name {
			return i
		}
	}
	return -1
}

// Rust/source normal command completion does not signal a successful hook's
// background work when it redirected stdio. Only consumers are fenced before
// sole Wait; a live unrelated group member is not itself cancellation authority.
func TestGitOwnedNormalSuccessPreservesRedirectedBackgroundHook(t *testing.T) {
	o, f := newGitOwnerFake()
	defer o.control.cancel()
	f.quiet = false // successful leader exited; hook-owned background still live
	if err := o.run(); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"quiet", "TERM", "KILL-group", "KILL-direct", "grace2s"} {
		if callIndex(f.calls, forbidden) >= 0 {
			t.Fatalf("normal background work was retired: %v", f.calls)
		}
	}
	if f.waits != 1 || callIndex(f.calls, "drain") > callIndex(f.calls, "fence") || callIndex(f.calls, "fence") > callIndex(f.calls, "Wait") {
		t.Fatal(f.calls)
	}
	before := append([]string{}, f.calls...)
	o.control.request() // a late request cannot signal a reaped numeric group
	if !reflect.DeepEqual(before, f.calls) {
		t.Fatal("late signal after Wait", f.calls)
	}
}
func TestGitOwnedCancellationKeepsLeaderUnreapedAcrossExactGrace(t *testing.T) {
	o, f := newGitOwnerFake()
	f.exited, f.quiet = false, false
	o.control.cancel()
	if err := o.run(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if f.waits != 1 || callIndex(f.calls, "TERM") < 0 || callIndex(f.calls, "grace2s") < callIndex(f.calls, "TERM") || callIndex(f.calls, "KILL-group") < callIndex(f.calls, "grace2s") || callIndex(f.calls, "Wait") < callIndex(f.calls, "KILL-group") {
		t.Fatal(f.calls)
	}
	for i, call := range f.calls {
		if (call == "TERM" || call == "KILL-group" || call == "KILL-direct") && (i == 0 || f.calls[i-1] != "probe") {
			t.Fatal("unfenced signal", f.calls)
		}
	}
	if callIndex(f.calls, "drain") > callIndex(f.calls, "Wait") || callIndex(f.calls, "fence") > callIndex(f.calls, "Wait") {
		t.Fatal("borrower after reaping", f.calls)
	}
}
func TestGitOwnedCapAndStreamRequestsRetireImmediatelyBeforeWait(t *testing.T) {
	o, f := newGitOwnerFake()
	f.exited, f.quiet = false, false
	o.control.request()
	if err := o.run(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if callIndex(f.calls, "TERM") >= 0 || callIndex(f.calls, "grace2s") >= 0 || callIndex(f.calls, "KILL-group") < 0 || f.waits != 1 {
		t.Fatal(f.calls)
	}
}
func TestGitOwnedReadCancellationUsesImmediateSourcePolicy(t *testing.T) {
	o, f := newGitOwnerFake()
	f.exited, f.quiet = false, false
	o.immediate = func() bool { return true }
	o.control.cancel()
	if err := o.run(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if callIndex(f.calls, "TERM") >= 0 || callIndex(f.calls, "grace2s") >= 0 || callIndex(f.calls, "KILL-group") < 0 {
		t.Fatal(f.calls)
	}
}
func TestGitOwnedTransientObservationFailureRetainsSameLeaseUntilProof(t *testing.T) {
	o, f := newGitOwnerFake()
	defer o.control.cancel()
	original := o.control
	lost := true
	o.observe = func() (bool, error) {
		if lost {
			return false, syscall.EIO
		}
		f.calls = append(f.calls, "probe")
		return true, nil
	}
	o.retry = func() {
		if o.control != original || o.authorityLost || f.waits != 0 || callIndex(f.calls, "TERM") >= 0 || callIndex(f.calls, "KILL-group") >= 0 {
			t.Fatal("lost original owner", f.calls)
		}
		lost = false
	}
	if err := o.run(); err != nil {
		t.Fatal(err)
	}
	if f.reports != 1 || f.waits != 1 {
		t.Fatalf("reports=%d waits=%d", f.reports, f.waits)
	}
}
func TestGitOwnedECHILDSealsAuthorityAgainstSamePIDReplacement(t *testing.T) {
	o, f := newGitOwnerFake()
	defer o.control.cancel()
	probes, retries := 0, 0
	o.observe = func() (bool, error) {
		probes++
		if probes == 1 {
			return false, syscall.ECHILD
		}
		return true, nil
	}
	end := errors.New("bounded fake retained-owner observation complete")
	o.retry = func() {
		retries++
		if !o.authorityLost {
			t.Fatal("ECHILD did not seal authority")
		}
		if retries == 3 {
			panic(end)
		}
	}
	defer func() {
		if got := recover(); got != end {
			t.Fatalf("fake retention did not end with sentinel: %v", got)
		}
		if probes != 1 || f.waits != 0 || f.reports != 1 || callIndex(f.calls, "quiet") >= 0 || callIndex(f.calls, "TERM") >= 0 || callIndex(f.calls, "KILL-group") >= 0 {
			t.Fatal(probes, f.waits, f.reports, f.calls)
		}
	}()
	_ = o.run()
	t.Fatal("permanently unproved owner returned")
}
func TestGitOwnedFailedSoleWaitSealsAllFurtherNativeAuthority(t *testing.T) {
	o, f := newGitOwnerFake()
	defer o.control.cancel()
	probes, probesAtFailure, retries := 0, 0, 0
	o.observe = func() (bool, error) { probes++; return true, nil }
	o.wait = func() (bool, error) { f.waits++; probesAtFailure = probes; return false, syscall.EIO }
	end := errors.New("bounded fake failed-Wait retention complete")
	o.retry = func() {
		retries++
		if !o.authorityLost {
			t.Fatal("failed sole Wait did not seal authority")
		}
		if retries == 3 {
			panic(end)
		}
	}
	defer func() {
		if got := recover(); got != end {
			t.Fatalf("fake retention did not end with sentinel: %v", got)
		}
		if probes != probesAtFailure || f.waits != 1 || f.reports != 1 || callIndex(f.calls, "quiet") >= 0 || callIndex(f.calls, "TERM") >= 0 || callIndex(f.calls, "KILL-group") >= 0 {
			t.Fatal(probes, probesAtFailure, f.waits, f.reports, f.calls)
		}
	}()
	_ = o.run()
	t.Fatal("failed sole-Wait owner returned")
}
func TestGitOwnedCancellationDuringConsumerDrainCannotReapFirst(t *testing.T) {
	o, f := newGitOwnerFake()
	defer o.control.cancel()
	f.quiet = false
	first := true
	o.drain = func(context.Context) error {
		f.calls = append(f.calls, "drain")
		if first {
			first = false
			o.control.request()
		}
		return nil
	}
	if err := o.run(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if callIndex(f.calls, "KILL-group") < 0 || callIndex(f.calls, "Wait") < callIndex(f.calls, "KILL-group") {
		t.Fatal(f.calls)
	}
}
func TestGitOwnedFailedQuiescenceRetainsGraceAndSoleWait(t *testing.T) {
	o, f := newGitOwnerFake()
	f.exited, f.quiet = false, false
	o.control.cancel()
	failed := true
	o.quiet = func() (bool, error) {
		if f.exited && failed {
			return false, syscall.EIO
		}
		return f.quiet, nil
	}
	o.retry = func() {
		if f.waits != 0 {
			t.Fatal("Wait before group proof")
		}
		failed = false
	}
	if err := o.run(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, x := range f.calls {
		counts[x]++
	}
	if counts["TERM"] != 1 || counts["grace2s"] != 1 || counts["KILL-group"] != 1 || f.waits != 1 || f.reports != 1 {
		t.Fatal(f.calls, f.waits, f.reports)
	}
}
func TestGitOwnedNormalConsumerErrorStillFencesBeforeWait(t *testing.T) {
	o, f := newGitOwnerFake()
	defer o.control.cancel()
	readErr := errors.New("source pipe error")
	o.drain = func(context.Context) error { f.calls = append(f.calls, "drain"); return readErr }
	if err := o.run(); !errors.Is(err, readErr) {
		t.Fatal(err)
	}
	if f.waits != 1 || callIndex(f.calls, "fence") > callIndex(f.calls, "Wait") || callIndex(f.calls, "TERM") >= 0 {
		t.Fatal(f.calls)
	}
}

func TestGitOwnedMCPZeroWaitDelayRetainsConsumerUntilCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		p := &gitPipeDrain{stdout: io.NopCloser(strings.NewReader("")), stderr: io.NopCloser(strings.NewReader("")), done: make(chan struct{})}
		done := make(chan error, 1)
		go func() { done <- p.join(ctx, 0) }()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("MCP acquired an extra IO deadline: %v", err)
		default:
		}
		cancel()
		synctest.Wait()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}
func TestGitOwnedInteractiveBorrowerFencesBeforeSoleWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o, f := newGitOwnerFake()
		o.control.cancel()
		borrower := make(chan struct{})
		o.drain = func(context.Context) error { <-borrower; return nil }
		done := make(chan error, 1)
		go func() { done <- o.run() }()
		synctest.Wait()
		if f.waits != 0 {
			t.Fatal("reaped while original transaction borrower was active")
		}
		close(borrower)
		synctest.Wait()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if f.waits != 1 {
			t.Fatal(f.waits)
		}
	})
}

func TestGitOwnedNilAndDirectStdioNeverAcquirePipeConsumers(t *testing.T) {
	cmd := &exec.Cmd{Stdin: os.Stdin, Stdout: nil, Stderr: os.Stderr}
	p, err := prepareGitPipes(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if cmd.Stdin != os.Stdin || cmd.Stdout != nil || cmd.Stderr != os.Stderr || p.stdin != nil || p.stdout != nil || p.stderr != nil || len(p.prepared) != 0 {
		t.Fatal("direct/null descriptors replaced by a pipe")
	}
	p.start()
	if err := p.join(context.Background(), time.Nanosecond); err != nil {
		t.Fatal("direct/null streams acquired WaitDelay", err)
	}
}
func TestGitOwnedRealWriterStdioKeepsOwnedPipeConsumers(t *testing.T) {
	var output bytes.Buffer
	cmd := &exec.Cmd{Stdout: &output, Stderr: io.Discard}
	p, err := prepareGitPipes(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if p.stdout == nil || p.stderr == nil || p.out != &output || p.errOut != io.Discard || p.stdin != nil {
		t.Fatal("real writers lost source pipe semantics")
	}
}

func TestGitOwnedTermExitSkipsKillAndRetainsSoleWait(t *testing.T) {
	o, f := newGitOwnerFake()
	f.exited, f.quiet = false, false
	o.term = func() error {
		f.calls = append(f.calls, "TERM")
		f.exited, f.quiet = true, true
		return nil
	}
	o.control.cancel()
	if err := o.run(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if f.waits != 1 || callIndex(f.calls, "TERM") < 0 || callIndex(f.calls, "grace2s") < callIndex(f.calls, "TERM") || callIndex(f.calls, "Wait") < callIndex(f.calls, "grace2s") {
		t.Fatal(f.calls, f.waits)
	}
	for _, forbidden := range []string{"KILL-group", "KILL-direct"} {
		if callIndex(f.calls, forbidden) >= 0 {
			t.Fatalf("unexpected %s after quiescent TERM exit: %v", forbidden, f.calls)
		}
	}
}
