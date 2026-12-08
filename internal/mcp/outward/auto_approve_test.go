package outward

import (
	"strings"
	"testing"
)

func TestSourceAutoApproveTargetValidation(t *testing.T) {
	for _, tc := range []struct {
		kind, target string
		toggle       bool
		want         string
		irreversible bool
		failure      string
	}{
		{"tool", " otto.create_pr ", true, "create_pr", false, ""},
		{"tool", "merge_pr", false, "", false, "needs the second explicit toggle"},
		{"tool", "otto.merge_pr", true, "merge_pr", true, ""},
		{"tool", "get_context_packet", false, "", false, "not a mutating tool"},
		{"tool", "no_such_tool", false, "", false, "unknown otto tool"},
		{"category", " Git ", false, "Git", false, ""},
		{"category", "Git", true, "", false, "a category rule never covers irreversible"},
		{"category", "Not here", false, "", false, "unknown category"},
		{"unknown", "create_pr", false, "", false, "target_kind must be 'tool' or 'category'"},
	} {
		target, flag, err := ValidateAutoApproveTarget(tc.kind, tc.target, tc.toggle)
		if tc.failure != "" {
			if err == nil || !strings.Contains(err.Error(), tc.failure) {
				t.Fatal(tc, err)
			}
		} else if err != nil || target != tc.want || flag != tc.irreversible {
			t.Fatal(tc, target, flag, err)
		}
	}
}
