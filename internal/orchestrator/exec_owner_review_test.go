//go:build darwin || linux

package orchestrator

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"otto/internal/ownedcommand"
)

func cliExecFakeDrains(stdout, stderr []byte) *cliExecDrains {
	return &cliExecDrains{stdout: newCLIExecCapture(io.NopCloser(bytes.NewReader(stdout))), stderr: newCLIExecCapture(io.NopCloser(bytes.NewReader(stderr))), delay: time.Hour}
}
func cliExecFakeNotification() *ownedcommand.ExitNotification {
	return ownedcommand.NewExitNotification(func() error { return nil })
}
func TestCLIExecOwnedPreparationAndPromptModesWithoutLaunch(t *testing.T) {
	args := []string{"exec", "--yes"}
	prompt := "---\nname: x\n---\n--literal"
	positional := cliExecArguments(args, nil, prompt)
	flag := "--prompt"
	named := cliExecArguments(args, &flag, prompt)
	if !reflect.DeepEqual(positional, []string{"exec", "--yes", "--", prompt}) || !reflect.DeepEqual(named, []string{"exec", "--yes", "--prompt=" + prompt}) || !reflect.DeepEqual(args, []string{"exec", "--yes"}) {
		t.Fatal("source prompt placement/input ownership lost", positional, named, args)
	}
	command := prepareCLIExec("/never-executed", positional, "raw/alias/../cwd")
	if command.Dir != "raw/alias/../cwd" || command.Env != nil || command.Stdin != nil || command.Cancel != nil || command.WaitDelay != time.Second || command.SysProcAttr == nil || !command.SysProcAttr.Setpgid {
		t.Fatal("original cwd/env/stdin/group/pipe-grace contract changed", command)
	}
	if !reflect.DeepEqual(command.Args, append([]string{"/never-executed"}, positional...)) {
		t.Fatal("literal argv changed", command.Args)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := RunCLIExec(ctx, "/never-executed", nil, prompt, "", time.Second); !errors.Is(err, context.Canceled) {
		t.Fatal("pre-admission cancel changed", err)
	}
	if _, err := RunCLIExec(context.Background(), "/never-executed", nil, prompt, "", 0); err == nil || err.Error() != "upstream: '/never-executed' timed out after 0s" {
		t.Fatal("zero-timeout source error changed", err)
	}
}
func TestCLIExecOwnedNaturalCompletionPreservesBackgroundPolicyWithoutLaunch(t *testing.T) {
	drains := cliExecFakeDrains([]byte("complete output"), []byte("diagnostic"))
	waits, signals := 0, 0
	owner := &cliExecOwner{notification: cliExecFakeNotification(), drains: drains, observe: func() (bool, error) { return true, nil }, retire: func() error { signals++; return nil }, soleWait: func() (bool, error) {
		waits++
		if !drains.joined() {
			t.Error("sole Wait preceded copier joins")
		}
		return true, nil
	}}
	if err := owner.wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if waits != 1 || signals != 0 || string(drains.stdout.data) != "complete output" {
		t.Fatal("natural completion retired background or lost output", waits, signals)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	_ = owner.attempt(canceled)
	if waits != 1 || signals != 0 {
		t.Fatal("sealed owner signaled/reaped after original completion", waits, signals)
	}
}
func TestCLIExecOwnedCancellationSignalsBeforePipeGraceWithoutLaunch(t *testing.T) {
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	defer outW.Close()
	defer errW.Close()
	drains := &cliExecDrains{stdout: newCLIExecCapture(outR), stderr: newCLIExecCapture(errR), delay: time.Hour}
	exited := atomic.Bool{}
	notified := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	events := []string{}
	owner := &cliExecOwner{notification: ownedcommand.NewExitNotification(func() error { <-notified; return nil }), drains: drains, observe: func() (bool, error) { return exited.Load(), nil }}
	owner.retire = func() error {
		events = append(events, "signal")
		exited.Store(true)
		close(notified)
		_ = outW.Close()
		_ = errW.Close()
		return nil
	}
	owner.soleWait = func() (bool, error) {
		events = append(events, "wait")
		if !drains.joined() || drains.expired.Load() {
			t.Error("cancel waited for grace or skipped copier join")
		}
		return true, nil
	}
	if err := owner.wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(events, []string{"signal", "wait"}) {
		t.Fatal("cancel signal was late or Wait repeated", events)
	}
}
func TestCLIExecOwnedInheritedPipeDeadlineAndNonzeroPriorityWithoutLaunch(t *testing.T) {
	for _, nonzero := range []bool{false, true} {
		t.Run(map[bool]string{false: "success-waitdelay", true: "exit-error-wins"}[nonzero], func(t *testing.T) {
			reader, writer := io.Pipe()
			defer writer.Close()
			drains := &cliExecDrains{stdout: newCLIExecCapture(io.NopCloser(strings.NewReader("stdout"))), stderr: newCLIExecCapture(reader), delay: 5 * time.Millisecond}
			written := make(chan struct{})
			go func() { _, _ = writer.Write([]byte("retained prefix")); close(written) }()
			<-written
			exit := errors.New("controlled nonzero exit")
			waits, signals := 0, 0
			owner := &cliExecOwner{notification: cliExecFakeNotification(), drains: drains, observe: func() (bool, error) { return true, nil }, retire: func() error { signals++; return nil }, soleWait: func() (bool, error) {
				waits++
				if !drains.joined() {
					t.Error("deadline did not join actual reader")
				}
				select {
				case <-drains.timerDone:
				default:
					t.Error("timer callback not joined before sole Wait")
				}
				if nonzero {
					return true, exit
				}
				return true, nil
			}}
			err := owner.wait(context.Background())
			if nonzero {
				if !errors.Is(err, exit) || errors.Is(err, exec.ErrWaitDelay) {
					t.Fatal("nonzero source status overwritten by inherited pipe error", err)
				}
			} else if !errors.Is(err, exec.ErrWaitDelay) {
				t.Fatal("one-grace pipe semantics lost", err)
			}
			if waits != 1 || signals != 0 || string(drains.stderr.data) != "retained prefix" {
				t.Fatal("normal inherited descriptor policy/output changed", waits, signals)
			}
		})
	}
}
func TestCLIExecOwnedECHILDNeverRegainsAuthorityOrReapsWithoutLaunch(t *testing.T) {
	observes, signals, waits := 0, 0, 0
	lost := true
	owner := &cliExecOwner{notification: cliExecFakeNotification(), drains: cliExecFakeDrains(nil, nil), observe: func() (bool, error) {
		observes++
		if lost {
			return false, syscall.ECHILD
		}
		return true, nil
	}, retire: func() error { signals++; return nil }, soleWait: func() (bool, error) { waits++; return true, nil }}
	err := owner.attempt(context.Background())
	var unproved interface{ UnprovedChildOwnership() }
	if !errors.As(err, &unproved) || !errors.Is(err, syscall.ECHILD) {
		t.Fatal("lost original lease was treated as exit", err)
	}
	lost = false // A later unrelated numeric PID must never restore lost authority.
	_ = owner.attempt(context.Background())
	if observes != 1 || signals != 0 || waits != 0 {
		t.Fatal("ECHILD owner reused numeric identity", observes, signals, waits)
	}
	<-owner.drains.stdout.done
	<-owner.drains.stderr.done
}
func TestCLIExecOwnedTransientProofRetainsSameControllerUntilJoinWithoutLaunch(t *testing.T) {
	failed := true
	waits, retries := 0, 0
	notification := cliExecFakeNotification()
	drains := cliExecFakeDrains([]byte("original"), nil)
	owner := &cliExecOwner{notification: notification, drains: drains, observe: func() (bool, error) {
		if failed {
			return false, syscall.EIO
		}
		return true, nil
	}, retire: func() error { t.Error("natural background was retired"); return nil }, soleWait: func() (bool, error) { waits++; return true, nil }}
	owner.retry = func() {
		retries++
		if owner.notification != notification || owner.drains != drains || owner.waited {
			t.Error("unproved original owner was replaced/reaped")
		}
		failed = false
	}
	if err := owner.wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if waits != 1 || retries != 1 || string(drains.stdout.data) != "original" {
		t.Fatal("original lease retry was lost", waits, retries)
	}
}
func TestCLIExecOwnedFailedSoleWaitNeverRetriesReapingWithoutLaunch(t *testing.T) {
	waits, signals := 0, 0
	owner := &cliExecOwner{notification: cliExecFakeNotification(), drains: cliExecFakeDrains(nil, nil), observe: func() (bool, error) { return true, nil }, retire: func() error { signals++; return nil }, soleWait: func() (bool, error) { waits++; return false, syscall.ECHILD }}
	err := owner.attempt(context.Background())
	var unproved interface{ UnprovedChildOwnership() }
	if !errors.As(err, &unproved) {
		t.Fatal("missing sole Wait proof returned ordinary completion", err)
	}
	_ = owner.attempt(context.Background())
	if waits != 1 || signals != 0 {
		t.Fatal("failed Wait allowed another signal/reap", waits, signals)
	}
}
func TestCLIExecOwnedLateCancelStillPrecedesSoleWaitWithoutLaunch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	observes := 0
	events := []string{}
	owner := &cliExecOwner{notification: cliExecFakeNotification(), drains: cliExecFakeDrains(nil, nil)}
	owner.observe = func() (bool, error) {
		observes++
		if observes == 3 {
			cancel()
		}
		return true, nil
	}
	owner.retire = func() error { events = append(events, "signal"); return nil }
	owner.soleWait = func() (bool, error) { events = append(events, "wait"); return true, nil }
	if err := owner.wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(events, []string{"signal", "wait"}) {
		t.Fatal("late cancel escaped original-child fence", events)
	}
}

type cliExecFakeStatus struct {
	code   int
	status syscall.WaitStatus
}

func (s cliExecFakeStatus) ExitCode() int { return s.code }
func (s cliExecFakeStatus) Sys() any      { return s.status }
func TestCLIExecOwnedExactExitSignalAndRuneDiagnosticsWithoutLaunch(t *testing.T) {
	for _, test := range []struct {
		status cliExecFakeStatus
		want   string
	}{
		{cliExecFakeStatus{code: 7, status: 7 << 8}, "exit status: 7"},
		{cliExecFakeStatus{code: -1, status: syscall.WaitStatus(syscall.SIGTERM)}, "signal: 15 (SIGTERM)"},
		{cliExecFakeStatus{code: -1, status: syscall.WaitStatus(syscall.SIGSEGV) | 0x80}, "signal: 11 (SIGSEGV) (core dumped)"},
	} {
		if got := cliExecStatus(test.status); got != test.want {
			t.Fatal("source exit status changed", got, test.want)
		}
	}
	raw := append([]byte{0xff}, []byte(strings.Repeat("λ", 210))...)
	err := cliExecFailure("literal-cli", cliExecFakeStatus{code: 7, status: 7 << 8}, raw)
	if err.Error() != "upstream: 'literal-cli' exited with exit status: 7: �"+strings.Repeat("λ", 199) {
		t.Fatal("source lossy200rune error changed", err)
	}
}
