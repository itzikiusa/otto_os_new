package product

import (
	"context"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestSourceBuildInjectBundleAssemblesContentAndExcludesDiscardedQuestions(t *testing.T) {
	repo, svc := serviceFixture(t)
	ctx := context.Background()
	story, e := repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "jira", AccountID: "absent", SourceKey: "BUNDLE-1", Title: "Bundle Test Story", URL: "https://example.com/BUNDLE-1", IssueType: ptr("Story"), Stage: "imported", TreeKind: "story", CreatedBy: "user"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "source", Title: "Bundle Test Story", BodyMD: "As a user I want the bundle to work correctly.", CreatedBy: "user"}); e != nil {
		t.Fatal(e)
	}
	analysis, e := repo.CreateAnalysis(ctx, productrepo.NewAnalysis{StoryID: story.ID, Status: "done", CreatedBy: "user"})
	if e != nil {
		t.Fatal(e)
	}
	if e = repo.SetAnalysisStatus(ctx, analysis.ID, "done", ptr("Key insight: needs testing."), true); e != nil {
		t.Fatal(e)
	}
	answered, e := repo.CreateQuestion(ctx, productrepo.NewQuestion{StoryID: story.ID, Text: "What is the acceptance criterion?", Category: "general", CreatedBy: "user"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.UpdateQuestion(ctx, answered.ID, productrepo.QuestionPatch{Status: ptr("answered"), Answer: ptr(ptr("The system must pass all integration tests."))}); e != nil {
		t.Fatal(e)
	}
	discarded, e := repo.CreateQuestion(ctx, productrepo.NewQuestion{StoryID: story.ID, Text: "This question should be discarded and hidden.", Category: "general", CreatedBy: "user"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.UpdateQuestion(ctx, discarded.ID, productrepo.QuestionPatch{Status: ptr("discarded")}); e != nil {
		t.Fatal(e)
	}
	run, e := repo.CreateTestcaseRun(ctx, story.ID, "user")
	if e != nil {
		t.Fatal(e)
	}
	tc, e := repo.AddTestcase(ctx, productrepo.NewTestcase{RunID: run.ID, StoryID: story.ID, Title: "Approved test case title", Category: "happy", Priority: "high", StepsJSON: `{"preconditions":[],"steps":["Do the thing"],"expected":"It works"}`})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.UpdateTestcase(ctx, tc.ID, productrepo.TestcasePatch{Status: ptr("approved")}); e != nil {
		t.Fatal(e)
	}
	if _, e = repo.CreateLearning(ctx, productrepo.NewLearning{WorkspaceID: "ws", Kind: "pattern", Title: "Always write tests first", Body: "TDD leads to better design.", RefsJSON: "[]", CreatedBy: "user"}); e != nil {
		t.Fatal(e)
	}
	bundle, e := svc.BuildInjectBundle(ctx, story.ID)
	if e != nil {
		t.Fatal(e)
	}
	md := bundle.Markdown
	if !strings.Contains(md, "Bundle Test Story") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "The system must pass all integration tests.") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "Approved test case title") {
		t.Fatal(md)
	}
	if !strings.Contains(md, "Always write tests first") {
		t.Fatal(md)
	}
	if strings.Contains(md, "This question should be discarded and hidden.") {
		t.Fatal(md)
	}
}
func TestSourceSavedDraftRequirementsReachAgentContextAndInjection(t *testing.T) {
	repo, svc := serviceFixture(t)
	ctx := context.Background()
	d, e := svc.CreateDraft(ctx, "ws", "user", ptr("Refunds"))
	if e != nil {
		t.Fatal(e)
	}
	requirement := "Refunds above 100 require manager approval."
	if _, e = svc.UpdateDraftBody(ctx, d.Story.ID, "Refunds", requirement, "user"); e != nil {
		t.Fatal(e)
	}
	text, e := svc.BuildAgentContext(ctx, d.Story.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(text, requirement) {
		t.Fatal(text)
	}
	bundle, e := svc.BuildInjectBundle(ctx, d.Story.ID)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(bundle.Markdown, requirement) {
		t.Fatal(bundle)
	}
	v, e := svc.BestContentVersion(ctx, d.Story.ID)
	if e != nil || v == nil {
		t.Fatal(v, e)
	}
	if v.BodyMD != requirement {
		t.Fatal(v)
	}
	if _, e = repo.AddVersion(ctx, productrepo.NewVersion{StoryID: d.Story.ID, Kind: "suggested", Title: "Refunds", BodyMD: "Reviewed suggestion", CreatedBy: "user"}); e != nil {
		t.Fatal(e)
	}
	text, e = svc.BuildAgentContext(ctx, d.Story.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(text, "Reviewed suggestion") {
		t.Fatal(text)
	}
	bundle, e = svc.BuildInjectBundle(ctx, d.Story.ID)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(bundle.Markdown, "Reviewed suggestion") {
		t.Fatal(bundle)
	}
}
func TestSourceBuildAgentContextIncludesTranscriptBody(t *testing.T) {
	repo, svc := serviceFixture(t)
	ctx := context.Background()
	d, e := svc.CreateDraft(ctx, "ws", "user", ptr("Context Test"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.CreateTranscript(ctx, productrepo.NewTranscript{StoryID: d.Story.ID, Title: "Planning meeting", Body: "We discussed requirements and agreed on scope XYZ.", CreatedBy: "user"}); e != nil {
		t.Fatal(e)
	}
	text, e := svc.BuildAgentContext(ctx, d.Story.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(text, "Transcripts") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "We discussed requirements and agreed on scope XYZ.") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "Planning meeting") {
		t.Fatal(text)
	}
}
func TestInjectionKeepsSourceLatestOnlyAndGlobalLearningKinds(t *testing.T) {
	repo, svc := serviceFixture(t)
	ctx := context.Background()
	d, e := svc.CreateDraft(ctx, "ws", "user", nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.AddVersion(ctx, productrepo.NewVersion{StoryID: d.Story.ID, Kind: "plan", BodyMD: "  exact plan  "}); e != nil {
		t.Fatal(e)
	}
	old, e := repo.CreateTestcaseRun(ctx, d.Story.ID, "user")
	if e != nil {
		t.Fatal(e)
	}
	c, e := repo.AddTestcase(ctx, productrepo.NewTestcase{StoryID: d.Story.ID, RunID: old.ID, Title: "old approved"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.UpdateTestcase(ctx, c.ID, productrepo.TestcasePatch{Status: ptr("approved")}); e != nil {
		t.Fatal(e)
	}
	if _, e = repo.CreateTestcaseRun(ctx, d.Story.ID, "user"); e != nil {
		t.Fatal(e)
	}
	for _, kind := range []string{"pattern", "avoid", "other"} {
		if _, e = repo.CreateLearning(ctx, productrepo.NewLearning{WorkspaceID: "foreign-provenance", Kind: kind, Title: kind, Body: "global " + kind}); e != nil {
			t.Fatal(e)
		}
	}
	b, e := svc.BuildInjectBundle(ctx, d.Story.ID)
	if e != nil || strings.Contains(b.Markdown, "old approved") || !strings.Contains(b.Markdown, "exact plan") || !strings.Contains(b.Markdown, "global avoid") || strings.Contains(b.Markdown, "global other") {
		t.Fatal(b, e)
	}
	text, e := svc.BuildAgentContext(ctx, d.Story.ID, ptr("  inspect boundary  "))
	if e != nil || !strings.Contains(text, "## FOCUS — pay special attention to:\ninspect boundary") || !strings.Contains(text, "global other") {
		t.Fatal(text, e)
	}
}
