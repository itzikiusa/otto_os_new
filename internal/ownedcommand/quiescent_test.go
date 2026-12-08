package ownedcommand

import (
	"errors"
	"syscall"
	"testing"
	"time"
)

func TestOwnedCleanupNeedsObservedQuiescenceAfterSignals(t *testing.T) {
	probes, groups := 0, 0
	e := AwaitGroupQuiescent(func() (bool, error) { probes++; return true, nil }, func() (bool, error) { groups++; return groups == 3, nil }, time.Second)
	if e != nil || probes != 3 || groups != 3 {
		t.Fatal(probes, groups, e)
	}
}
func TestOwnedCleanupECHILDAndDeadlineNeverClaimCompletion(t *testing.T) {
	if e := AwaitGroupQuiescent(func() (bool, error) { return false, syscall.ECHILD }, func() (bool, error) { t.Fatal("group afterownershiplost"); return false, nil }, time.Second); !errors.Is(e, syscall.ECHILD) {
		t.Fatal(e)
	}
	if e := AwaitGroupQuiescent(func() (bool, error) { return true, nil }, func() (bool, error) { return false, nil }, time.Millisecond); e == nil {
		t.Fatal("unjoined group falsely completed")
	}
}
