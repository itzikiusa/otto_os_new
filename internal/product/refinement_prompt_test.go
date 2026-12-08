package product

import (
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestSourceRefinementPromptIncludesHistoryStoryAndDiscoveryContext(t *testing.T) {
	h := []productrepo.RefinementMessage{{Role: "user", Body: "add edge cases"}, {Role: "agent", Body: "sure, which?"}}
	p := BuildRefinementPrompt("Login flow", "As a user I log in.", ptr("Affected: auth-svc, gateway."), []string{"Map auth flow"}, []string{"- mock.png (image/png) at /data/product/attachments/s1/a1.png"}, h, "tighten the AC for lockout")
	if !strings.Contains(p, "single JSON object") {
		t.Fatal(p)
	}
	if !strings.Contains(p, "As a user I log in.") {
		t.Fatal(p)
	}
	if !strings.Contains(p, "Affected: auth-svc") {
		t.Fatal(p)
	}
	if !strings.Contains(p, "Map auth flow") {
		t.Fatal(p)
	}
	if !strings.Contains(p, "/data/product/attachments/s1/a1.png") {
		t.Fatal(p)
	}
	if !strings.Contains(p, "PO: add edge cases") {
		t.Fatal(p)
	}
	if !strings.Contains(p, "Agent: sure, which?") {
		t.Fatal(p)
	}
	if !strings.Contains(p, "tighten the AC for lockout") {
		t.Fatal(p)
	}
}
func TestSourceRefinementParseExtractsReplyAndUpdatedBody(t *testing.T) {
	reply, updated, summary := ParseRefinementTurn(`Here you go: {"reply":"updated the ACs","updated_story_md":"# New body","summary":"added lockout AC"}`)
	if reply != "updated the ACs" {
		t.Fatal(reply)
	}
	if updated == nil || *updated != "# New body" {
		t.Fatal(updated)
	}
	if summary == nil || *summary != "added lockout AC" {
		t.Fatal(summary)
	}
}
func TestSourceRefinementParseMalformedPreservesReplyNoUpdate(t *testing.T) {
	raw := "I couldn't format JSON but here are my thoughts..."
	reply, updated, summary := ParseRefinementTurn(raw)
	if reply != raw {
		t.Fatal(reply)
	}
	if updated != nil {
		t.Fatal(updated)
	}
	if summary != nil {
		t.Fatal(summary)
	}
}
func TestSourceRefinementParseNullUpdatedIsNone(t *testing.T) {
	reply, updated, _ := ParseRefinementTurn(`{"reply":"no change needed","updated_story_md":null,"summary":null}`)
	if reply != "no change needed" {
		t.Fatal(reply)
	}
	if updated != nil {
		t.Fatal(updated)
	}
}
func TestSourceRefinementParseSkipsDecoyObjectBeforeReply(t *testing.T) {
	reply, updated, _ := ParseRefinementTurn("The flag lives in `{\"feature\":\"lockout\",\"enabled\":true}`. {\"reply\":\"added the lockout AC\",\"updated_story_md\":\"# Body v2\"}")
	if reply != "added the lockout AC" {
		t.Fatal(reply)
	}
	if updated == nil || *updated != "# Body v2" {
		t.Fatal(updated)
	}
}
func TestRefinementPromptBudgetCountsUnicodeAndNewMessageComesLast(t *testing.T) {
	report := strings.Repeat("界", 1601)
	p := BuildRefinementPrompt("T", "body", &report, []string{strings.Repeat("語", 1601)}, nil, []productrepo.RefinementMessage{{Role: "unknown", Body: "historic"}}, "latest")
	if strings.Contains(p, strings.Repeat("界", 1601)) || !strings.Contains(p, strings.Repeat("界", 1600)+"…") {
		t.Fatal("discovery budget", p)
	}
	if !strings.Contains(p, strings.Repeat("語", 1600)+"…") {
		t.Fatal("task budget")
	}
	if !strings.HasSuffix(p, "## New message from the PO\nPO: latest\n") {
		t.Fatal(p)
	}
	if !strings.Contains(p, "PO: historic") {
		t.Fatal(p)
	}
	p = BuildRefinementPrompt("T", "body", nil, []string{"hidden without report"}, nil, nil, "m")
	if strings.Contains(p, "hidden without report") {
		t.Fatal(p)
	}
}
func TestRefinementParserPreservesWhitespaceAndRejectsInvalidValue(t *testing.T) {
	for _, raw := range []string{`{"reply":4}`, `{"reply":"yes","x":1e999}`, `{"reply":"\ud800"}`} {
		reply, u, s := ParseRefinementTurn(raw)
		if reply != raw || u != nil || s != nil {
			t.Fatal(raw, reply, u, s)
		}
	}
	reply, u, s := ParseRefinementTurn(`{"reply":"  yes  ","updated_story_md":" \n ","summary":" \t "}`)
	if reply != "  yes  " || u != nil || s != nil {
		t.Fatal(reply, u, s)
	}
}
