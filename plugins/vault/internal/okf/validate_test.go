package okf

import (
	"slices"
	"testing"
)

func TestIndexValidationRules(t *testing.T) {
	rows := []Row{
		{Path: "index.md", Reserved: true, HasFrontmatter: true, FrontmatterJSON: `{"okf_version":"0.2"}`},
		{Path: "pkg/index.md", Reserved: true, HasFrontmatter: true, FrontmatterJSON: `{}`},
		{Path: "pkg/log.md", Reserved: true, HasFrontmatter: true, HeadingsJSON: `[{"level":2,"text":" issues ","line":5},{"level":2,"text":"2026-12-06","line":6}]`},
		{Path: "pkg/old.md", HasFrontmatter: true, ParseError: true},
		{Path: "pkg/service.md", HasFrontmatter: true, FrontmatterJSON: `{"timestamp":"2025-01-01","generated":null,"verified":[{"by":"local","at":"bad"}],"sources":[null],"status":"experimental","stale_after":null}`},
	}
	batch := Validate(rows)
	if want := []string{"E3:pkg/index.md", "E3:pkg/log.md", "E1:pkg/old.md", "E2:pkg/service.md"}; !slices.Equal(keys(batch.Errors), want) {
		t.Fatalf("unexpected errors: %v", batch.Errors)
	}
	if want := []string{"W5:pkg/log.md", "W1:pkg/service.md", "W3:pkg/service.md", "W6:pkg/service.md", "W6:pkg/service.md", "W6:pkg/service.md", "W6:pkg/service.md", "W6:pkg/service.md"}; !slices.Equal(keys(batch.Warnings), want) {
		t.Fatalf("unexpected warnings: %v", batch.Warnings)
	}
	if !slices.Equal(batch.NoteDirs, []string{"pkg"}) || !slices.Equal(batch.IndexDirs, []string{"", "pkg"}) {
		t.Fatalf("unexpected directories: %+v", batch)
	}
}

func TestMetadataDateRules(t *testing.T) {
	for _, value := range []string{"2024-02-29 23:11:60.1234567890z", "2025-01-02t03:04:05−23:59", "0000-02-29T01:02:03+00:00"} {
		if !validDatetime(value) {
			t.Fatalf("rejected %q", value)
		}
	}
	for _, value := range []string{"2025-02-29T01:02:03Z", "2025-01-02T1:04:05Z", "2025-01-02T01:04:05,3Z", "2025-01-02T01:04:05+24:00", "2025-01-02T01:04:05Z "} {
		if validDatetime(value) {
			t.Fatalf("accepted %q", value)
		}
	}
}

func keys(findings []Finding) []string {
	keys := make([]string, 0, len(findings))
	for _, finding := range findings {
		keys = append(keys, finding.Rule+":"+finding.Path)
	}
	return keys
}
