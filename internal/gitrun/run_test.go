package gitrun

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"syscall"
	"testing"
	"time"
)

// These callbacks never launch or signal a process; they exercise the real
// retained-owner protocol and exact caller buffer lifetime.
func fakeLease(events *[]string) *childLease {
	return &childLease{observeFn: func() (bool, error) { *events = append(*events, "observe"); return true, nil }, quietFn: func() (bool, error) { *events = append(*events, "quiet"); return true, nil }, groupFn: func() error { *events = append(*events, "group"); return nil }, directFn: func() error { *events = append(*events, "direct"); return nil }, waitFn: func() (bool, error) { *events = append(*events, "wait"); return true, nil }, drainFn: func() { *events = append(*events, "drain") }, closeIOFn: func() { *events = append(*events, "close-io") }}
}
func TestNaturalExitDrainsBeforeSoleWaitWithoutKillingBackgroundGroup(t *testing.T) {
	events := []string{}
	c := fakeLease(&events)
	c.quietFn = func() (bool, error) { t.Fatal("natural success inspected/retired background group"); return false, nil }
	c.groupFn = func() error { t.Fatal("natural success killed background group"); return nil }
	if err := c.finish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !c.joined || !reflect.DeepEqual(events, []string{"observe", "observe", "drain", "wait"}) {
		t.Fatal(c.joined, events)
	}
	if err := c.finish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 {
		t.Fatal("joined original waited twice", events)
	}
}
func TestCancelledLeaseFencesGroupAndJoinsCaptureBeforeSoleWait(t *testing.T) {
	events := []string{}
	c := fakeLease(&events)
	exited := false
	c.observeFn = func() (bool, error) { events = append(events, "observe"); return exited, nil }
	c.groupFn = func() error { events = append(events, "group"); exited = true; return nil }
	c.quietFn = func() (bool, error) { events = append(events, "quiet"); return exited, nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.finish(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	group, drain, wait := -1, -1, -1
	for i, v := range events {
		if v == "group" {
			group = i
		}
		if v == "drain" {
			drain = i
		}
		if v == "wait" {
			wait = i
		}
	}
	if group < 1 || events[group-1] != "observe" || drain <= group || wait <= drain || !c.joined {
		t.Fatal(events, c.joined)
	}
}
func TestLostOriginalWaitAuthorityNeverReacquiresNumericPID(t *testing.T) {
	events := []string{}
	c := fakeLease(&events)
	probes := 0
	c.observeFn = func() (bool, error) { probes++; return false, syscall.ECHILD }
	if err := c.finish(context.Background()); !errors.Is(err, syscall.ECHILD) {
		t.Fatal(err)
	}
	c.observeFn = func() (bool, error) { t.Fatal("lost authority reacquired by numeric PID"); return true, nil }
	if err := c.finish(context.Background()); !errors.Is(err, syscall.ECHILD) {
		t.Fatal(err)
	}
	if c.joined || probes != 1 || !reflect.DeepEqual(events, []string{"close-io", "drain"}) {
		t.Fatal(c.joined, events, probes)
	}
}
func TestFailedSoleWaitWithoutProofPermanentlySealsOriginalOwner(t *testing.T) {
	for _, failure := range []error{nil, errors.New("wait returned without process state")} {
		events := []string{}
		c := fakeLease(&events)
		waits := 0
		c.waitFn = func() (bool, error) { waits++; return false, failure }
		first := c.finish(context.Background())
		if first == nil || c.joined || waits != 1 {
			t.Fatal("failed sole Wait accepted", first, c.joined, waits)
		}
		c.observeFn = func() (bool, error) { t.Fatal("failed Wait reacquired numeric PID authority"); return true, nil }
		c.quietFn = func() (bool, error) { t.Fatal("failed Wait inspected later group"); return true, nil }
		c.groupFn = func() error { t.Fatal("failed Wait signalled group"); return nil }
		c.directFn = func() error { t.Fatal("failed Wait signalled process"); return nil }
		c.waitFn = func() (bool, error) { t.Fatal("failed Wait retried on later PID"); return true, nil }
		if again := c.finish(context.Background()); again != first || c.joined {
			t.Fatal("failed Wait did not keep permanent seal", again, c.joined)
		}
	}
}
func TestECHILDCannotBePositiveReapedProof(t *testing.T) {
	events := []string{}
	c := fakeLease(&events)
	c.waitFn = func() (bool, error) { return true, syscall.ECHILD }
	if err := c.finish(context.Background()); !errors.Is(err, syscall.ECHILD) || c.joined {
		t.Fatal("ECHILD falsely joined", err, c.joined)
	}
	c.observeFn = func() (bool, error) { t.Fatal("ECHILD reobserved a later PID"); return true, nil }
	if err := c.finish(context.Background()); !errors.Is(err, syscall.ECHILD) || c.joined {
		t.Fatal(err, c.joined)
	}
}
func TestSameControllerRetainsStackAndOriginalErrorUntilPositiveRetry(t *testing.T) {
	events := []string{}
	c := fakeLease(&events)
	failure := errors.New("temporary original observer failure")
	recovered := false
	c.observeFn = func() (bool, error) {
		events = append(events, "observe")
		if !recovered {
			return false, failure
		}
		return true, nil
	}
	warnings, pauses := 0, 0
	err := complete(context.Background(), c, func(delay time.Duration) {
		pauses++
		if c.joined {
			t.Fatal("retry after joined")
		}
		if pauses == 3 {
			recovered = true
		}
	}, func() { warnings++ })
	if !errors.Is(err, failure) || !c.joined || warnings != 1 || pauses != 3 {
		t.Fatal(err, c.joined, warnings, pauses)
	}
	waits := 0
	for _, event := range events {
		if event == "wait" {
			waits++
		}
	}
	if waits != 1 {
		t.Fatal("same original child not waited exactly once", events)
	}
}
func TestCancellationCannotTurnFailedGroupProofIntoWait(t *testing.T) {
	events := []string{}
	c := fakeLease(&events)
	c.observeFn = func() (bool, error) { return false, nil }
	denied := errors.New("group permission denied")
	c.groupFn = func() error { return denied }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.finish(ctx); !errors.Is(err, denied) {
		t.Fatal(err)
	}
	if c.joined {
		t.Fatal("failed retirement joined")
	}
	for _, v := range events {
		if v == "wait" {
			t.Fatal("wait after failed group proof")
		}
	}
}
func TestOriginalExitErrorKeepsSourceIdentityAndClassification(t *testing.T) {
	events := []string{}
	c := fakeLease(&events)
	expected := &exec.ExitError{}
	c.waitFn = func() (bool, error) { events = append(events, "wait"); return true, expected }
	if actual := c.finish(context.Background()); actual != expected {
		t.Fatal("source exit error wrapped or replaced")
	}
	if !c.joined {
		t.Fatal("actual exit error lost join")
	}
}
func TestCommandPreparationDisablesRawContextWatcherWithoutChangingSelection(t *testing.T) {
	cmd := &exec.Cmd{Path: "/captured/git", Args: []string{"git", "-C", "/repo", "status"}, Dir: "/repo", Env: []string{"HOME=/captured", "GIT_CONFIG_PARAMETERS=source"}, Cancel: func() error { t.Fatal("raw Cancel called"); return nil }}
	beforeArgs, beforeEnv := append([]string{}, cmd.Args...), append([]string{}, cmd.Env...)
	if err := prepare(cmd); err != nil {
		t.Fatal(err)
	}
	if cmd.Cancel != nil || cmd.WaitDelay != 0 || cmd.Path != "/captured/git" || cmd.Dir != "/repo" || !reflect.DeepEqual(cmd.Args, beforeArgs) || !reflect.DeepEqual(cmd.Env, beforeEnv) {
		t.Fatal("selection/environment changed")
	}
}
func TestPrecancelledRunNeverStartsOrRewritesCommand(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	cmd := &exec.Cmd{Path: "/must-never-run", Cancel: func() error { called = true; return nil }}
	if err := Run(ctx, cmd); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if called || cmd.Process != nil || cmd.Cancel == nil {
		t.Fatal("cancelled caller mutated or started command")
	}
}
