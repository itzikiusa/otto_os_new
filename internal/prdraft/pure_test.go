package prdraft

import (
	"strings"
	"testing"
)

// Source modules/pr_draft.rs tests, preserving each original expected value.
func TestSourceJiraKeyParsedFromBranch(t *testing.T) {
	for _, tc := range []struct{ branch, want string }{{"feature/PROJ-16232-rate-limit", "PROJ-16232"}, {"PROJ-445", "PROJ-445"}, {"bugfix/PROJ-7", "PROJ-7"}, {"main", ""}, {"hotfix/no-key-here", ""}, {"release/NOTES-final", ""}} {
		if got := JiraKeyFromBranch(tc.branch); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}
func TestSourceJiraPrefixedWhenMissingLeftAloneWhenPresent(t *testing.T) {
	for _, tc := range []struct{ subject, key, want string }{{"feat(bonus): add id column", "PROJ-16519", "PROJ-16519 feat(bonus): add id column"}, {"PROJ-16519 feat: add id", "PROJ-16519", "PROJ-16519 feat: add id"}, {"feat: add id (PROJ-16519)", "PROJ-16519", "feat: add id (PROJ-16519)"}} {
		if got := EnsureJiraInSubject(tc.subject, tc.key); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	if got := EnsureJiraInCommit("fix: thing\n\n- detail one\n- detail two", "PROJ-7"); got != "PROJ-7 fix: thing\n\n- detail one\n- detail two" {
		t.Fatal(got)
	}
	if got := EnsureJiraInCommit("chore: bump", "AB-1"); got != "AB-1 chore: bump" {
		t.Fatal(got)
	}
}
func TestSourceComposePassthroughWhenNoSkill(t *testing.T) {
	if got := ComposePrompt("", "BASE PROMPT"); got != "BASE PROMPT" {
		t.Fatal(got)
	}
}
func TestSourceComposePrependsSkill(t *testing.T) {
	if got := ComposePrompt("SKILL", "BASE"); got != "SKILL\n\n---\n\nBASE" {
		t.Fatal(got)
	}
}
func TestSourceParsePRDraftSkipsBracesBeforeDraft(t *testing.T) {
	for _, tc := range []struct{ text, title, desc string }{{"Drafted from the `fn x() {}` change: {\"title\":\"Fix x\",\"description\":\"Body\"}", "Fix x", "Body"}, {"The `if a {` guard moved. {\"title\":\"T\",\"description\":\"D\"}", "T", "D"}, {"just prose {}", "branch", "just prose {}"}} {
		title, desc := ParsePRDraft(tc.text, "branch")
		if title != tc.title || desc != tc.desc {
			t.Fatal(tc, title, desc)
		}
	}
}
func TestPromptSourceByteCapAndJiraTitleOnlyInstructions(t *testing.T) {
	diff := strings.Repeat("界", 14000)
	got := BuildPrompt("feature/AB-1", "main", diff, "")
	if !strings.Contains(got, "PR title prefix") || !strings.Contains(got, "do NOT put the key, a Jira link, or a Jira hostname anywhere in the description body.") || !strings.Contains(got, "(diff truncated for brevity)\n\nDIFF:\n") {
		t.Fatal(got[:min(len(got), 1000)])
	}
	_, tail, ok := strings.Cut(got, "DIFF:\n")
	if !ok || len(tail) != 39999 || !strings.HasSuffix(tail, "界") {
		t.Fatal(len(tail))
	}
	if got := NoPRChangesMessage("feature", "main", true); got != "no commits between 'feature' and 'main' — your changes are not committed yet. Commit your changes first: the PR includes commits only" {
		t.Fatal(got)
	}
}
