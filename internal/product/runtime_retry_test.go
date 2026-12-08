package product

import (
	"context"
	"otto/internal/productrepo"
	"otto/internal/workspaces"
	"testing"
)

func TestSourceRetryPreservesSelectedModelAndLegacyEmptyDefault(t *testing.T) {
	if got := retryModel(" selected-model "); got == nil || *got != "selected-model" {
		t.Fatal(got)
	}
	if got := retryModel("  "); got != nil {
		t.Fatal(got)
	}
}
func TestRetryRejectsForeignAnalysisAndKeepsActualRow(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "T", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	a, e := o.Repository.CreateAnalysis(ctx, productrepo.NewAnalysis{StoryID: story.ID, Status: "running", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	row, e := o.Repository.AddAnalysisAgent(ctx, productrepo.NewAnalysisAgent{AnalysisID: a.ID, Name: "L", Status: "error"})
	if e != nil {
		t.Fatal(e)
	}
	if e = r.RetryAnalysisAgent(ctx, RetryRequest{Workspace: workspaces.Workspace{ID: "ws"}, UserID: "owner", AnalysisID: "foreign", AgentID: row.ID}); e != nil {
		t.Fatal(e)
	}
	current, e := o.Repository.GetAnalysisAgent(ctx, row.ID)
	if e != nil || current.Status != "error" || current.SessionID != nil {
		t.Fatal(current, e)
	}
}
func TestRetryUnsafeRouteIDsFailBeforeProviderOrEscapedWrite(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "T", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	// Source route confinement occurs after the persisted agent/analysis lookup;
	// use a real SQLite identity containing traversal rather than a fake row.
	a, e := o.Repository.CreateAnalysis(ctx, productrepo.NewAnalysis{StoryID: story.ID, Status: "running", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Store.Writer.Exec(`UPDATE product_analyses SET id='../../escaped' WHERE id=?`, a.ID); e != nil {
		t.Fatal(e)
	}
	row, e := o.Repository.AddAnalysisAgent(ctx, productrepo.NewAnalysisAgent{AnalysisID: "../../escaped", Name: "L", Provider: "fixture", Status: "error"})
	if e != nil {
		t.Fatal(e)
	}
	if e = r.RetryAnalysisAgent(ctx, RetryRequest{Workspace: workspaces.Workspace{ID: "ws"}, UserID: "owner", AnalysisID: "../../escaped", AgentID: row.ID}); e != nil {
		t.Fatal(e)
	}
	current, e := o.Repository.GetAnalysisAgent(ctx, row.ID)
	if e != nil || current.Error == nil || *current.Error != "retry: unsafe analysis id" || current.SessionID != nil {
		t.Fatal(current, e)
	}
}
