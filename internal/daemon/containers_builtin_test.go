//go:build !otto_containers_installed_only && (darwin || linux)

package daemon

import (
	"net/http"
	"strings"
	"testing"

	"otto/internal/core"
)

func TestContainerListOversizeRetainsCompleteLeadingRows(t *testing.T) {
	rows, err := parseContainerList([]byte("["+containerListRunningRaw+`,{"Id":"part`), true)
	if err != nil || !rows.Truncated || len(rows.Containers) != 1 || rows.Containers[0].Name != "api" ||
		len(rows.Stacks) != 1 || rows.Stacks[0].Total != 1 {
		t.Fatalf("oversized inventory discarded the complete leading Docker row: %+v %v", rows, err)
	}
	for _, raw := range []string{"x", `[{"Id":`} {
		_, err := parseContainerList([]byte(raw), true)
		if status, _ := core.AsProblem(err); status != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized inventory without a complete row: %q %v", raw, err)
		}
	}
}

func TestContainerLogsScanLimitWithholdsCursor(t *testing.T) {
	input := containerReadInput{Operation: "logs", ID: "fixture", Timestamps: true}
	first := "1970-01-01T00:00:43.123Z first\n"
	full := first + "1970-01-01T00:00:44.123Z second\n"
	atBoundary, err := readContainerLogs(input, strings.NewReader(full), int64(len(first)))
	if err != nil || !atBoundary.Truncated || !atBoundary.BoundaryUnknown || atBoundary.NextSince != nil ||
		len(atBoundary.Lines) != 1 || atBoundary.Lines[0].Text != "first" {
		t.Fatalf("unsafe progress beyond the known scan boundary: %+v %v", atBoundary, err)
	}
	complete, err := readContainerLogs(input, strings.NewReader(full), int64(len(full)))
	if err != nil || complete.Truncated || complete.BoundaryUnknown || complete.NextSince == nil || *complete.NextSince != 44 {
		t.Fatalf("exact EOF lost its cursor: %+v %v", complete, err)
	}
}
