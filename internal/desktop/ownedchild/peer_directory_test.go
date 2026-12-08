package ownedchild

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestPeerDirectoryRetainsFittingCapturedTMPAndNoFallback(t *testing.T) {
	var bases []string
	path, e := allocatePeerDirectory("/private/short", "/private/tmp", 104, func(base, pattern string) (string, error) {
		bases = append(bases, base)
		if pattern != "otto-owned-peer-" {
			t.Fatal("unexpected pattern")
		}
		return base + "/otto-owned-peer-123", nil
	}, func(string) error { t.Fatal("removed fitting owned directory"); return nil })
	if e != nil || path != "/private/short/otto-owned-peer-123" || !reflect.DeepEqual(bases, []string{"/private/short"}) {
		t.Fatalf("%s %v %#v", path, e, bases)
	}
}
func TestPeerDirectoryLongUTF8TMPFallbackDoesNotLoosenKernelBudget(t *testing.T) {
	primary := "/private/" + strings.Repeat("é", 55)
	var bases, removed []string
	path, e := allocatePeerDirectory(primary, "/private/tmp", 104, func(base, _ string) (string, error) {
		bases = append(bases, base)
		return base + "/otto-owned-peer-123", nil
	}, func(p string) error { removed = append(removed, p); return nil })
	if e != nil || path != "/private/tmp/otto-owned-peer-123" || len([]byte(path+"/host.sock")) >= 104 || !reflect.DeepEqual(bases, []string{primary, "/private/tmp"}) || !reflect.DeepEqual(removed, []string{primary + "/otto-owned-peer-123"}) {
		t.Fatalf("%s %v bases%#v removed%#v", path, e, bases, removed)
	}
}
func TestPeerDirectoryAllocationAndOwnedEmptyRemovalErrorsNeverHide(t *testing.T) {
	sentinel := errors.New("private allocation failed")
	calls := 0
	if _, e := allocatePeerDirectory("/primary", "/private/tmp", 104, func(string, string) (string, error) { calls++; return "", sentinel }, func(string) error { return nil }); !errors.Is(e, sentinel) || calls != 1 {
		t.Fatal("allocation silently fell back", e, calls)
	}
	calls = 0
	if _, e := allocatePeerDirectory("/"+strings.Repeat("a", 110), "/private/tmp", 104, func(base, _ string) (string, error) { calls++; return base + "/allocated", nil }, func(string) error { return sentinel }); !errors.Is(e, sentinel) || calls != 1 {
		t.Fatal("failed removal lost original owned empty directory", e, calls)
	}
}
