package automation

import (
	"context"
	"errors"
	"otto/internal/core"
	"reflect"
	"testing"
)

func TestGoalCaptureRejectsOptionBaseBeforeAnyGit(t *testing.T) {
	base := "--output=should-never-be-opened"
	_, e := CaptureGoalWork(context.Background(), "/nonexistent/private-fixture", &base)
	var domain core.Error
	if !errors.As(e, &domain) || domain.Kind != core.Invalid || domain.Detail != "invalid goal base" {
		t.Fatal(e)
	}
}
func TestGoalCaptureSourceFilterDriverArgsAreSortedDeduplicatedAndLiteral(t *testing.T) {
	listing := []byte("filter.z.clean command\nfilter.a.smudge command\nfilter.z.required true\nfilter.a.process command\nfilter.odd.extra command\nfilter.bad!name.clean command\nfilter.λ.clean command\nnotfilter.x.clean command\n")
	got := goalDiffSafetyArgs(listing)
	want := []string{"--attr-source=4b825dc642cb6eb9a060e54bf8d69288fbee4904", "-c", "filter.a.clean=", "-c", "filter.a.smudge=", "-c", "filter.a.process=", "-c", "filter.odd.extra.clean=", "-c", "filter.odd.extra.smudge=", "-c", "filter.odd.extra.process=", "-c", "filter.z.clean=", "-c", "filter.z.smudge=", "-c", "filter.z.process="}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
}
