package mongodb

import (
	"context"
	"errors"
	"otto/internal/ownedcommand"
	"reflect"
	"syscall"
	"testing"
)

func TestMongoshOwnedQuietExitDrainsBeforeSoleWait(t *testing.T) {
	var calls []string
	reaped := false
	o := mongoshOwnership{
		observe: func() (bool, error) {
			if reaped {
				t.Fatal("observation after Wait released original identity")
			}
			return true, nil
		},
		quiescent: func() (bool, error) { return true, nil },
		group:     func() error { t.Fatal("quiet natural exit signaled group"); return nil },
		direct:    func() error { t.Fatal("quiet natural exit signaled child"); return nil },
		drain:     func() { calls = append(calls, "drain") },
		wait:      func() (bool, error) { calls = append(calls, "wait"); reaped = true; return true, nil },
	}
	n := ownedcommand.NewExitNotification(func() error { return nil })
	joined, err := mongoshWaitAttempt(context.Background(), n, o)
	if !joined || err != nil || !reflect.DeepEqual(calls, []string{"drain", "wait"}) {
		t.Fatal(joined, err, calls)
	}
}

func TestMongoshOwnedCancellationFencesBothSignalsBeforeDrainAndWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	exited, quiet, reaped, probes := false, false, false, 0
	var calls []string
	o := mongoshOwnership{
		observe: func() (bool, error) {
			if reaped {
				t.Fatal("probe after sole Wait")
			}
			probes++
			return exited, nil
		},
		quiescent: func() (bool, error) { return quiet, nil },
		group:     func() error { calls = append(calls, "group"); return syscall.ESRCH },
		direct:    func() error { calls = append(calls, "direct"); exited, quiet = true, true; return nil },
		drain: func() {
			if !exited || !quiet {
				t.Fatal("drain before owned cleanup")
			}
			calls = append(calls, "drain")
		},
		wait: func() (bool, error) { calls = append(calls, "wait"); reaped = true; return true, nil },
	}
	joined, err := mongoshWaitAttempt(ctx, nil, o)
	if !joined || !errors.Is(err, context.Canceled) || probes < 4 || !reflect.DeepEqual(calls, []string{"group", "direct", "drain", "wait"}) {
		t.Fatal(joined, err, probes, calls)
	}
}

func TestMongoshOwnedLostIdentityCannotDrainSignalOrReap(t *testing.T) {
	for _, notified := range []bool{false, true} {
		var n *ownedcommand.ExitNotification
		if notified {
			n = ownedcommand.NewExitNotification(func() error { return syscall.ECHILD })
		}
		o := mongoshOwnership{
			observe:   func() (bool, error) { return false, syscall.ECHILD },
			quiescent: func() (bool, error) { t.Fatal("quiescence without identity"); return false, nil },
			group:     func() error { t.Fatal("unowned group signal"); return nil },
			direct:    func() error { t.Fatal("unowned direct signal"); return nil },
			drain:     func() { t.Fatal("borrowed drains released on unproved ownership") },
			wait:      func() (bool, error) { t.Fatal("unowned Wait"); return true, nil },
		}
		joined, err := mongoshWaitAttempt(context.Background(), n, o)
		if joined || !errors.Is(err, syscall.ECHILD) {
			t.Fatal(notified, joined, err)
		}
	}
}

func TestMongoshOwnedUnprovedAttemptRetainsSameLeaseForRetry(t *testing.T) {
	first, waits, drains := true, 0, 0
	o := mongoshOwnership{
		observe: func() (bool, error) {
			if first {
				return false, syscall.ECHILD
			}
			return true, nil
		},
		quiescent: func() (bool, error) { return true, nil },
		group:     func() error { t.Fatal("unexpected signal"); return nil },
		direct:    func() error { t.Fatal("unexpected direct signal"); return nil },
		drain:     func() { drains++ },
		wait:      func() (bool, error) { waits++; return true, nil },
	}
	joined, err := mongoshWaitAttempt(context.Background(), nil, o)
	if joined || !errors.Is(err, syscall.ECHILD) || waits != 0 || drains != 0 {
		t.Fatal(joined, err, waits, drains)
	}
	first = false
	joined, err = mongoshWaitAttempt(context.Background(), nil, o)
	if !joined || err != nil || waits != 1 || drains != 1 {
		t.Fatal(joined, err, waits, drains)
	}
}

func TestMongoshOwnedRetainedCancellationReturnsOnlyAfterPositiveJoin(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	observations, drains, waits := 0, 0, 0
	retained := true
	o := mongoshOwnership{
		observe: func() (bool, error) {
			if !retained {
				t.Fatal("owner observation after cleanup")
			}
			observations++
			if observations == 1 {
				return false, syscall.EAGAIN
			}
			return true, nil
		},
		quiescent: func() (bool, error) { return true, nil },
		group:     func() error { t.Fatal("quiet original group signaled"); return nil },
		direct:    func() error { t.Fatal("quiet original child signaled"); return nil },
		drain:     func() { drains++ },
		wait:      func() (bool, error) { waits++; retained = false; return true, nil },
	}
	err := mongoshWaitOwned(ctx, nil, o)
	if !errors.Is(err, context.Canceled) || retained || drains != 1 || waits != 1 || observations < 2 {
		t.Fatal(err, retained, drains, waits, observations)
	}
}
