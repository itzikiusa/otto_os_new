//go:build !otto_git_plugin_only

package review

import (
	"otto/internal/gitservice"
	"testing"
)

func TestSourceUntrackedOmissionMarkerMatches(t *testing.T) {
	if gitservice.UntrackedOmittedMarker != DiffOmittedMarker {
		t.Fatal("shared diff marker diverged")
	}
	if !DiffIsPartial("--- a/big.log\n+++ b/big.log\n" + gitservice.UntrackedOmittedMarker + "too many untracked files — read the file on disk)\n") {
		t.Fatal("partial")
	}
}
