package daemon

import (
	"reflect"
	"testing"

	"otto/internal/idedap"
)

func TestLocalBreakpointUpdateClearsRemovedSourceAndKeepsVerifiedUnchanged(t *testing.T) {
	enabled, disabled := true, false
	verified := true
	original := []localDebugBreakpoint{
		{Path: "/fixture/main.go", Line: 4, Enabled: &enabled, Verified: &verified},
		{Path: "/fixture/removed.go", Line: 5, Enabled: &enabled},
	}
	desired := []localDebugBreakpoint{
		{Path: "/fixture/main.go", Line: 4, Enabled: &enabled},
		{Path: "/fixture/removed.go", Line: 5, Enabled: &disabled},
		{Path: "/fixture/next.go", Line: 6, Enabled: &enabled},
	}
	got := planLocalBreakpointUpdates(original, desired)
	want := []localDebugBreakpointUpdate{
		{path: "/fixture/next.go", breakpoints: []idedap.DelveBreakpoint{{Path: "/fixture/next.go", Line: 6}}},
		{path: "/fixture/removed.go", breakpoints: []idedap.DelveBreakpoint{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wire updates = %#v, want %#v", got, want)
	}
	if desired[0].Verified == nil || !*desired[0].Verified || desired[1].Verified != nil {
		t.Fatalf("verification attached to wrong breakpoint: %#v", desired)
	}
}
