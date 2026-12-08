package swarmrules

import (
	"strings"
	"testing"
)

func TestSourceBudgetPredicate(t *testing.T) {
	if UnstartedScheduledStop != "stopped before the turn started" {
		t.Fatal(UnstartedScheduledStop)
	}
	for _, alias := range []string{"", "r"} {
		prefix := alias
		if prefix != "" {
			prefix += "."
		}
		want := "NOT (" + prefix + "status = 'stopped' AND " + prefix + "session_id IS NULL AND " + prefix + "kind = 'scheduled' AND " + prefix + "trigger = 'scheduled' AND " + prefix + "error IS 'stopped before the turn started')"
		if got := NotUnstartedScheduledStop(alias); got != want || strings.Contains(got, "error =") {
			t.Fatal(got, want)
		}
	}
}
