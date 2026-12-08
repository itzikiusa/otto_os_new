package ownedcommand

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func TestOriginalTerminationRequiresFreshOwnedObservation(t *testing.T) {
	for _, tc := range []struct {
		name       string
		exited     bool
		err        error
		wantSignal bool
	}{{"running", false, nil, true}, {"exited", true, nil, false}, {"lost-ownership", false, syscall.ECHILD, false}, {"probe-denied", false, syscall.EPERM, false}} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			signals := 0
			err := requestOriginalTermination(func() (bool, error) { calls++; return tc.exited, tc.err }, func() error { signals++; return nil })
			if calls != 1 || (signals == 1) != tc.wantSignal {
				t.Fatalf("calls=%d signals=%d", calls, signals)
			}
			if tc.err != nil && !errors.Is(err, tc.err) {
				t.Fatalf("lost ownership not preserved: %v", err)
			}
			if tc.err == nil && err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestOriginalTerminationSignalFailureDoesNotClaimJoin(t *testing.T) {
	err := requestOriginalTermination(func() (bool, error) { return false, nil }, func() error { return syscall.EPERM })
	var ownership OwnershipError
	if !errors.As(err, &ownership) || !errors.Is(err, syscall.EPERM) {
		t.Fatal(err)
	}
}
func TestStreamPIDIsOnlyOriginalMetadata(t *testing.T) {
	s := &Stream{lease: &capture{cmd: &exec.Cmd{Process: &os.Process{Pid: 41}}}}
	if s.PID() != 41 {
		t.Fatal(s.PID())
	}
	if (&Stream{}).PID() != 0 {
		t.Fatal("absent lease invented PID")
	}
}
