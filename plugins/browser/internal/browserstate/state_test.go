package browserstate

import (
	"strings"
	"testing"
)

func TestTabPatchPlansKeepReaderFetchAndLiveTitleSemantics(t *testing.T) {
	unchanged := "current"
	blank := " \t\u0085 "
	title := "  First\nSecond\u2003☃  "
	long := strings.Repeat("界", 301)
	for _, tc := range []struct {
		name  string
		input TabPatch
		title *string
		fetch bool
	}{
		{"reader fetches when title is absent", TabPatch{"reader", unchanged, true, nil}, nil, true},
		{"reader fetches when title is blank", TabPatch{"reader", unchanged, true, &blank}, nil, true},
		{"live keeps existing title", TabPatch{"live", unchanged, true, nil}, &unchanged, false},
		{"live accepts an empty current title", TabPatch{"live", "", true, nil}, ptr(""), false},
		{"provided title takes precedence", TabPatch{"reader", unchanged, true, &title}, ptr("First Second ☃"), false},
		{"title-only still updates", TabPatch{"reader", unchanged, false, &title}, ptr("First Second ☃"), false},
		{"whitespace-only title without navigation is a no-op", TabPatch{"reader", unchanged, false, &blank}, nil, false},
		{"cap uses Unicode scalars", TabPatch{"live", unchanged, false, &long}, ptr(strings.Repeat("界", 300)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := PlanTabPatch(tc.input)
			if got.FetchReaderTitle != tc.fetch || !equalTitle(got.Title, tc.title) {
				t.Fatalf("unexpected tab plan: %+v", got)
			}
		})
	}
}

func TestHistoryControlsAndTargets(t *testing.T) {
	for _, tc := range []struct {
		input         History
		back, forward bool
		target        *int64
	}{
		{History{0, 0, "back"}, false, false, nil},
		{History{0, 3, "back"}, false, true, nil},
		{History{0, 3, "forward"}, false, true, ptr(int64(1))},
		{History{1, 3, "back"}, true, true, ptr(int64(0))},
		{History{2, 3, "forward"}, true, false, nil},
		{History{-1, 3, "forward"}, false, true, ptr(int64(0))},
		{History{1, 3, ""}, true, true, nil},
	} {
		got := ProjectHistory(tc.input)
		sameTarget := got.Target == nil && tc.target == nil ||
			got.Target != nil && tc.target != nil && *got.Target == *tc.target
		if got.CanGoBack != tc.back || got.CanGoForward != tc.forward || !sameTarget {
			t.Fatalf("history %+v projected to %+v", tc.input, got)
		}
	}
}

func ptr[T any](value T) *T { return &value }

func equalTitle(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
