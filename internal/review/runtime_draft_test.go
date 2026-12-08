//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSourceCommitDraftPromptCapsUTF8AndKeepsJiraOnlyInSubjectInstruction(t *testing.T) {
	diff := strings.Repeat("x", 39999) + "💡tail"
	got := CommitDraftPrompt(diff, true, "feature/PROJ-23-work", "skill")
	if !utf8.ValidString(got) || !strings.HasPrefix(got, "skill\n\n---\n\n") || !strings.Contains(got, "the STAGED changes") || !strings.Contains(got, "PROJ-23") || !strings.Contains(got, "(diff truncated for brevity)") {
		t.Fatal(got[:200])
	}
	if !strings.HasSuffix(got, strings.Repeat("x", 39999)) || strings.Contains(got, "💡") {
		t.Fatal("not a source UTF8 byte-boundary cap")
	}
	if got := ParseCommitDraft("```text\n fix: patch\n\n- body\n``` "); got != "fix: patch\n\n- body" {
		t.Fatal(got)
	}
	if got := ParseCommitDraft("```withoutnewline```"); got != "withoutnewline" {
		t.Fatal(got)
	}
}
func TestRuntimeDraftsRejectCanceledAdmissionBeforeActualGitOrSession(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	users, e := r.o.Users.List(ctx)
	must(t, e)
	repo, e := r.o.GitStore.GetRepo(ctx, q.RepoID)
	must(t, e)
	must(t, r.Close(ctx))
	if _, e = r.DraftPR(ctx, users[0], repo, DraftPRRequest{}); e == nil {
		t.Fatal("closed runtime admitted PR draft")
	}
	if _, e = r.DraftCommit(ctx, users[0], repo); e == nil {
		t.Fatal("closed runtime admitted commit draft")
	}
	if r.o.Manager.LiveCount() != 0 {
		t.Fatal("closed draft created session")
	}
}
func TestReviewHTTPDraftRequestsExtractBeforeEditorRole(t *testing.T) {
	f := newReviewHTTPFixture(t)
	base := "/api/v1/repos/" + f.q.RepoID
	reviewHTTPStatus(t, f.call("POST", base+"/pr/draft", "viewer", `{"base":1}`), 422)
	reviewHTTPStatus(t, f.call("POST", base+"/pr/draft", "viewer", `{"base":"main"}`), 403)
	reviewHTTPStatus(t, f.call("POST", base+"/draft-commit-message", "viewer", ""), 403)
}
