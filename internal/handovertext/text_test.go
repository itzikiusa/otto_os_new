package handovertext

import (
	"strings"
	"testing"
)

func TestSourceTailCapKeepsRecentAndMarksTruncation(t *testing.T) {
	if TailCap("short", 100) != "short" {
		t.Fatal("short")
	}
	c := TailCap("0123456789", 4)
	if !strings.HasSuffix(c, "6789") || !strings.HasPrefix(c, "…(earlier context trimmed)") {
		t.Fatal(c)
	}
}
func TestSourceTailCapRespectsCharBoundaries(t *testing.T) {
	if got := TailCap("ααααα", 3); got != "…(earlier context trimmed)\nα" {
		t.Fatal(got)
	}
}
func TestSourceStripANSIRemovesColorAndCursorMoves(t *testing.T) {
	if got := StripANSI("\x1b[1;32mhello\x1b[0m\r\n\x1b[2Kworld\x07"); got != "hello\nworld" {
		t.Fatal(got)
	}
}
func TestSourceStripANSIRemovesOSCTitles(t *testing.T) {
	if got := StripANSI("\x1b]0;window title\x07kept"); got != "kept" {
		t.Fatal(got)
	}
}
func TestSourceTranscriptDigestExtractsRolesAndTools(t *testing.T) {
	jsonl := `{"type":"summary","summary":"meta"}` + "\n" + `{"message":{"role":"user","content":[{"type":"text","text":"add a feature"}]}}` + "\n" + `{"message":{"role":"assistant","content":[{"type":"text","text":"on it"},{"type":"tool_use","name":"Edit"}]}}` + "\n"
	d := TranscriptDigest(jsonl, 10000)
	for _, s := range []string{"USER: add a feature", "ASSISTANT: on it", "[tools: Edit]"} {
		if !strings.Contains(d, s) {
			t.Fatal(d)
		}
	}
}
func TestSourceTranscriptDigestHandlesStringContent(t *testing.T) {
	if got := TranscriptDigest(`{"message":{"role":"user","content":"plain string"}}`, 1000); !strings.Contains(got, "USER: plain string") {
		t.Fatal(got)
	}
}
func TestSourceComposePromptIncludesBriefAndFocus(t *testing.T) {
	p := ComposePrompt("claude", "the brief", "ship the API")
	for _, s := range []string{"another agent (claude)", "=== HANDOVER BRIEF ===\nthe brief", "ship the API"} {
		if !strings.Contains(p, s) {
			t.Fatal(p)
		}
	}
}
func TestSourceComposePromptOmitsEmptySections(t *testing.T) {
	p := ComposePrompt("codex", "", "   ")
	if strings.Contains(p, "HANDOVER BRIEF") || strings.Contains(p, "WHAT TO FOCUS ON") || !strings.Contains(p, "taking over an in-progress task") {
		t.Fatal(p)
	}
}
func TestSourceSummaryPromptWeavesInFocus(t *testing.T) {
	p := SummaryPrompt("some context", "the auth layer")
	if !strings.Contains(p, "prioritize: the auth layer") || !strings.Contains(p, "some context") {
		t.Fatal(p)
	}
}
func TestSourceSummaryPromptWithoutFocusHasNoPriorityLine(t *testing.T) {
	if p := SummaryPrompt("ctx", "  "); strings.Contains(p, "prioritize:") {
		t.Fatal(p)
	}
}

func TestTranscriptDigestSkipsMalformedNoiseAndKeepsSiblingBlocks(t *testing.T) {
	raw := "not-json\n" + `{"message":{"role":"system","content":"private"}}` + "\n" + `{"message":{"role":"user","content":[7,{"type":"text","text":"keep"},null,{"type":"tool_use","name":null},{"type":"tool_use","name":"Read"}]}}` + "\n" + `{"message":{"role":"user","content":"\ud800"}}`
	if got := TranscriptDigest(raw, 1000); got != "USER: keep\n  [tools: Read]\n" {
		t.Fatal(got)
	}
}
func TestFallbackBriefPreservesSourceRawContextCap(t *testing.T) {
	c := strings.Repeat("x", 8001)
	got := FallbackBrief(c)
	if !strings.HasPrefix(got, "(Automatic summary was unavailable — raw recent context from the previous agent follows.)\n\n…(earlier context trimmed)\n") || !strings.HasSuffix(got, strings.Repeat("x", 8000)) {
		t.Fatal(got)
	}
}
