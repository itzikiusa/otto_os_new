package product

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
	"testing"
)

func TestBlenderNaturalQuiescentExitPreservesStatusWithoutSignals(t *testing.T) {
	signals, waits := 0, 0
	exit := &exec.ExitError{}
	observed := func() (bool, error) { return true, nil }
	err := blenderWaitOwned(context.Background(), observed, func() error {
		return blenderStopObservedGroup(observed, func() (bool, error) { return true, nil }, func() error { signals++; return syscall.EPERM })
	}, func() error { waits++; return exit })
	if err != exit || signals != 0 || waits != 1 {
		t.Fatal("quiescent original child must preserve source ExitError without postmortem signals", err, signals, waits)
	}
}
func TestBlenderGroupQuiescenceNeverDiscardsLiveMembersOrOwnershipErrors(t *testing.T) {
	for _, mode := range []string{"live-leader", "live-descendant", "lost-leader", "unknown-group", "retire-failed"} {
		t.Run(mode, func(t *testing.T) {
			probes, groups, signals, waits := 0, 0, 0, 0
			probe := func() (bool, error) {
				probes++
				if mode == "lost-leader" {
					return false, syscall.ECHILD
				}
				return mode != "live-leader", nil
			}
			group := func() (bool, error) {
				groups++
				if mode == "unknown-group" {
					return false, syscall.EACCES
				}
				return false, nil
			}
			retire := func() error {
				signals++
				if mode == "retire-failed" {
					return blenderOwnershipError{syscall.EPERM}
				}
				return nil
			}
			err := blenderStopObservedGroup(probe, group, retire)
			switch mode {
			case "lost-leader":
				if !errors.Is(err, syscall.ECHILD) || groups != 0 || signals != 0 {
					t.Fatal(err, groups, signals)
				}
			case "unknown-group":
				var unproved blenderOwnershipError
				if !errors.Is(err, syscall.EACCES) || !errors.As(err, &unproved) || signals != 0 {
					t.Fatal(err, signals)
				}
			case "retire-failed":
				if !errors.Is(err, syscall.EPERM) {
					t.Fatal(err)
				}
				err = blenderWaitOwned(context.Background(), func() (bool, error) { return true, nil }, func() error { return blenderStopObservedGroup(probe, group, retire) }, func() error { waits++; return nil })
				if !errors.Is(err, syscall.EPERM) || waits != 0 {
					t.Fatal("unproved active-group cleanup claimed soleWait", err, waits)
				}
			default:
				if err != nil || signals != 1 {
					t.Fatal("live owned group was not retired", err, signals)
				}
				if mode == "live-leader" && groups != 0 {
					t.Fatal("running leader queried as quiescent", groups)
				}
			}
			if probes == 0 {
				t.Fatal("missing fresh original ownership observation")
			}
		})
	}
}
