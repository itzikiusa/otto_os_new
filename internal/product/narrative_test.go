package product

import (
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestSourceNarrativeFromTestsContainsStoryTitle(t *testing.T) {
	s := productrepo.ProductStory{Title: "Add Payment Gateway"}
	p := BuildImproveNarrativeFromTests(s, []productrepo.ProductTestcase{{Title: "Happy path checkout", Category: "happy", Status: "approved"}, {Title: "Invalid card number", Category: "validation", Status: "changes_requested", ReviewNote: ptr("Too generic, add specific error codes")}})
	wantPrompt(t, p, "Add Payment Gateway")
}
func TestSourceNarrativeFromTestsHighlightsChangesRequested(t *testing.T) {
	p := BuildImproveNarrativeFromTests(productrepo.ProductStory{Title: "Checkout Feature"}, []productrepo.ProductTestcase{{Title: "Invalid card number", Category: "validation", Status: "changes_requested", ReviewNote: ptr("Too generic, add specific error codes")}})
	wantPrompt(t, p, "Invalid card number")
	wantPrompt(t, p, "changes_requested")
	wantPrompt(t, p, "Too generic, add specific error codes")
}
func TestSourceNarrativeFromTestsFlagsNonemptyReviewNote(t *testing.T) {
	p := BuildImproveNarrativeFromTests(productrepo.ProductStory{Title: "My Story"}, []productrepo.ProductTestcase{{Title: "Edge case timeout", Category: "edge", Status: "approved", ReviewNote: ptr("Consider shorter timeout")}})
	wantPrompt(t, p, "Consider shorter timeout")
}
func TestSourceNarrativeFromClarificationsContainsAnsweredQuestion(t *testing.T) {
	p := BuildImproveNarrativeFromClarifications(productrepo.ProductStory{Title: "User Authentication Story"}, []productrepo.ProductQuestion{{Text: "What OAuth providers are supported?", Status: "answered", Answer: ptr("Google and GitHub only.")}, {Text: "Unanswered question", Status: "open"}}, nil)
	wantPrompt(t, p, "What OAuth providers are supported?")
	wantPrompt(t, p, "Google and GitHub only.")
	if strings.Contains(p, "Unanswered question") {
		t.Fatal("open question included")
	}
}
func TestSourceNarrativeFromClarificationsContainsNoteBody(t *testing.T) {
	p := BuildImproveNarrativeFromClarifications(productrepo.ProductStory{Title: "Payment Story"}, nil, []productrepo.ProductNote{{Body: "Remember to handle 3DS authentication flow", Section: ptr("security")}})
	wantPrompt(t, p, "Remember to handle 3DS authentication flow")
}
func TestNarrativeEmptyWhitespaceAndFeedbackCounts(t *testing.T) {
	s := productrepo.ProductStory{Title: "T", SourceKind: "jira", SourceKey: "J-1", Stage: "draft"}
	p := BuildImproveNarrativeFromTests(s, nil)
	wantPrompt(t, p, "## Test Cases\n\n(none)\n")
	if strings.Contains(p, "## Summary") {
		t.Fatal("empty source narrative has no summary")
	}
	p = BuildImproveNarrativeFromTests(s, []productrepo.ProductTestcase{{Title: "A", Status: "approved", ReviewNote: ptr("  ")}, {Title: "B", Status: "changes_requested", ReviewNote: ptr(" x ")}})
	wantPrompt(t, p, "### A\n")
	wantPrompt(t, p, "### [FEEDBACK] B\n")
	wantPrompt(t, p, "2 case(s) total: 1 approved, 1 with changes requested.")
	wantPrompt(t, p, "**PO Review Note:** x\n")
	p = BuildImproveNarrativeFromClarifications(s, []productrepo.ProductQuestion{{Status: "answered", Text: "q", Category: "general", Answer: ptr("  ")}}, []productrepo.ProductNote{{Section: ptr(""), Body: "n"}})
	if strings.Contains(p, "**Category:**") || strings.Contains(p, "**A:**") {
		t.Fatal("empty answer/general category rendered")
	}
	wantPrompt(t, p, "**[]** n")
}
