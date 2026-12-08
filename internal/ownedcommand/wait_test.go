package ownedcommand

import (
	"context"
	"errors"
	"reflect"
	"syscall"
	"testing"
)

func TestSourceFreshFenceBeforeEveryOwnedSignal(t *testing.T) {
	var calls []string
	if e := Retire(func() error { calls = append(calls, "probe"); return nil }, func() error { calls = append(calls, "group"); return syscall.ESRCH }, func() error { calls = append(calls, "direct"); return nil }); e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(calls, []string{"probe", "group", "probe", "direct"}) {
		t.Fatal(calls)
	}
	calls = nil
	if e := Retire(func() error { return syscall.ECHILD }, func() error { t.Fatal("unowned group signal"); return nil }, func() error { t.Fatal("unowned direct signal"); return nil }); e == nil {
		t.Fatal("lost ownership accepted")
	}
}
func TestSourceWaitNeverReapsECHILDAndQuietNaturalExitDoesNotSignal(t *testing.T) {
	if e := Wait(context.Background(), func() (bool, error) { return false, syscall.ECHILD }, func() error { t.Fatal("stop on ECHILD"); return nil }, func() error { t.Fatal("wait on ECHILD"); return nil }); !errors.Is(e, syscall.ECHILD) {
		t.Fatal(e)
	}
	if e := StopObservedGroup(func() (bool, error) { return true, nil }, func() (bool, error) { return true, nil }, func() error { t.Fatal("natural quiet group signaled"); return nil }); e != nil {
		t.Fatal(e)
	}
}
func TestSourceCancelledWaitRetiresBeforeSoleWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var calls []string
	e := Wait(ctx, func() (bool, error) { calls = append(calls, "observe"); return true, nil }, func() error { calls = append(calls, "retire"); return nil }, func() error { calls = append(calls, "wait"); return nil })
	if !errors.Is(e, context.Canceled) || !reflect.DeepEqual(calls, []string{"retire", "observe", "wait"}) {
		t.Fatal(calls, e)
	}
}
