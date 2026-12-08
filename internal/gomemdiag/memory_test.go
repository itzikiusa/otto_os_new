package gomemdiag

import (
	"runtime"
	"testing"
)

func TestProjectionPreservesDifferentHeapClasses(t *testing.T) {
	v := runtime.MemStats{HeapAlloc: 30, HeapInuse: 48, HeapIdle: 72, HeapReleased: 40, Sys: 160, StackInuse: 8, NumGC: 7, PauseTotalNs: 11}
	got, e := Project(v)
	if e != nil {
		t.Fatal(e)
	}
	if got.HeapAlloc != 30 || got.HeapInuse != 48 || got.HeapIdle != 72 || got.HeapReleased != 40 || got.Sys != 160 || got.StackInuse != 8 || got.NumGC != 7 || got.PauseTotalNs != 11 || got.IdleNotReleased != 32 || got.RuntimeNotReleased != 120 {
		t.Fatalf("different accounting classes collapsed: %#v", got)
	}
}
func TestImpossibleInjectedStatsNeverUnderflow(t *testing.T) {
	for _, v := range []runtime.MemStats{{HeapIdle: 1, HeapReleased: 2, Sys: 3}, {HeapIdle: 4, HeapReleased: 2, Sys: 1}} {
		if _, e := Project(v); e == nil {
			t.Fatal("invalid counter relation accepted")
		}
	}
}
func TestPrivateMarkerShapeRejectsExistingProfileOrForgedMode(t *testing.T) {
	root := "/private/tmp/oqn-diagnostic"
	body := []byte("otto-go-memdiag-v1\n" + root + "\n")
	if e := validateMarker(root, body, 0600, 501, 501); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{"/Users/owner/.otto", "/private/tmp/other", "/private/tmp/oqn-", "/private/tmp/oqn-a/../oqn-diagnostic"} {
		if e := validateMarker(bad, body, 0600, 501, 501); e == nil {
			t.Fatal("unsafe diagnostic profile", bad)
		}
	}
	if validateMarker(root, body, 0644, 501, 501) == nil || validateMarker(root, body, 0600, 502, 501) == nil || validateMarker(root, []byte("different marker"), 0600, 501, 501) == nil {
		t.Fatal("marker binding ignored")
	}
}
