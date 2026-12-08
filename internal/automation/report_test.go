package automation

import (
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/rusthash"
	"strings"
	"testing"
)

func TestReportSourceSummaryAndPrompt(t *testing.T) {
	w := WrapPrompt("Nightly", "do the thing")
	for _, part := range []string{Sentinel, "`---`", "do the thing", "Nightly", "untrusted input"} {
		if !strings.Contains(w, part) {
			t.Fatal(w)
		}
	}
	if ExtractSummary("# Title\n\nReviewed: 1\nNew comments: 1\n\n---\n\n## Details\nlots more") != "# Title\n\nReviewed: 1\nNew comments: 1" || ExtractSummary("summary line\n***\ndetails") != "summary line" || ExtractSummary("  hello  ") != "hello" {
		t.Fatal("summary rules")
	}
	s := ExtractSummary(strings.Repeat("世", 1000))
	if !strings.HasSuffix(s, "…") || len([]rune(s)) > 801 {
		t.Fatal(s)
	}
	p := AugmentReportPrompt("do it", "/private/out.md")
	for _, part := range []string{"do it", "/private/out.md", "/private/out.md.tmp", "Markdown report", "atomic rename", "LAST action"} {
		if !strings.Contains(p, part) {
			t.Fatal(p)
		}
	}
}
func TestReportSourceHashAndLegacyCompatibility(t *testing.T) {
	if ReportHash("hello world") != "s1:b94d27b9934d3e08" || ReportHash("  hello\n\n world \t") != ReportHash("hello world") || ReportHash("hello world") == ReportHash("hello  worlds") {
		t.Fatal("stable hash")
	}
	for _, stored := range []string{fmt.Sprintf("%016x", rusthash.HashString("hello world")), "b94d27b9934d3e08", "s1:b94d27b9934d3e08"} {
		if !ReportHashMatches(stored, " hello\n world") || ReportHashMatches(stored, "hello worlds") {
			t.Fatal(stored)
		}
	}
	if !ReportHashMatches(ReportHash("x  y"), "x y") || ReportHashMatches("s1:b94d27b9934d3e09", "hello world") {
		t.Fatal("versioned comparison")
	}
	if ReportHash("# Title\n\nReviewed: 1\n") != ReportHash("# Title\n  Reviewed:   1") || ReportHash("# Title\nReviewed: 1") == ReportHash("# Title\nReviewed: 2") {
		t.Fatal("report content")
	}
}
func TestReportRelativeNamesDestinationsAndSourcePolicies(t *testing.T) {
	now, e := chronotime.ParseRFC3339("2026-06-26T04:09:49Z")
	must(t, e)
	if ReportRel("T1", "R1", now) != "T1/reports/20260626T040949Z-R1.md" || ReportRel("T1", "R1", now) == ReportRel("T1", "R2", now) {
		t.Fatal("report collision")
	}
	for _, raw := range []string{`{}`, `{"type":false}`, `null`} {
		if DestinationKind(json.RawMessage(raw)) != "none" {
			t.Fatal(raw)
		}
	}
	if DestinationKind(json.RawMessage(`{"type":""}`)) != "" {
		t.Fatal("source preserves empty type")
	}
	if DeliveryMessage("Nightly", "summary") != "*Nightly*\n\nsummary" {
		t.Fatal("delivery message")
	}
	if !HeadlessFallbackOK("") || !HeadlessFallbackOK(" claude ") || HeadlessFallbackOK("codex") || HeadlessFallbackOK("agy") {
		t.Fatal("provider swapped")
	}
	if !SettlesSchedule("schedule", false) || SettlesSchedule("schedule", true) || SettlesSchedule("manual", false) || SettlesSchedule("manual", true) {
		t.Fatal("cursor policy")
	}
	if PlanCWD("worktree", true) != CWDWorktree || PlanCWD("none", true) != CWDDir || PlanCWD("worktree", false) != CWDScratch || PlanCWD("none", false) != CWDScratch {
		t.Fatal("cwd policy")
	}
}
