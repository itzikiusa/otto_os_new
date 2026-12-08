package product

import (
	"context"
	"otto/internal/events"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestReaperFinalizesInterruptedAnalysisAndNeverRetriesSummarizer(t *testing.T) {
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
	row, e := o.Repository.AddAnalysisAgent(ctx, productrepo.NewAnalysisAgent{AnalysisID: a.ID, Name: SummarizerNamePrefix + "fixture", Status: "waiting"})
	if e != nil {
		t.Fatal(e)
	}
	if e = r.ReapOrphanedAgentsOnStartup(ctx); e != nil {
		t.Fatal(e)
	}
	got, e := o.Repository.GetAnalysis(ctx, a.ID)
	if e != nil || got.Status != "partial" || got.Summary != InterruptedSummary || got.FinishedAt == nil {
		t.Fatal(got, e)
	}
	agent, e := o.Repository.GetAnalysisAgent(ctx, row.ID)
	if e != nil || agent.Status != "error" || agent.Error == nil || *agent.Error != "interrupted by daemon restart — re-run the analysis to re-summarize" || agent.SessionID != nil || agent.ResumeCount != 0 {
		t.Fatal(agent, e)
	}
	if rows, e := o.Manager.ListByWorkspace(ctx, "ws"); e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	if !IsSummarizerAgent(SummarizerNamePrefix+"x") || IsSummarizerAgent("x"+SummarizerNamePrefix) || IsSummarizerAgent("Summarizer x") {
		t.Fatal("source prefix check")
	}
}
func TestReaperResumeBudgetProducesActualErrorAndWarningWithoutProvider(t *testing.T) {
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
	row, e := o.Repository.AddAnalysisAgent(ctx, productrepo.NewAnalysisAgent{AnalysisID: a.ID, Name: "Lens", Status: "running"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Store.Writer.Exec(`UPDATE product_analysis_agents SET resume_count=2 WHERE id=?`, row.ID); e != nil {
		t.Fatal(e)
	}
	sub := o.Events.Subscribe()
	defer sub.Close()
	if e = r.ReapOrphanedAgentsOnStartup(ctx); e != nil {
		t.Fatal(e)
	}
	got, e := o.Repository.GetAnalysisAgent(ctx, row.ID)
	if e != nil || got.Status != "error" || got.Error == nil || !strings.Contains(*got.Error, "gave up after auto-resumes") || got.ResumeCount != 2 {
		t.Fatal(got, e)
	}
	ev, e := sub.TryRecv()
	if e != nil || ev.(events.Notice).Level != "warn" || ev.(events.Notice).Title != "Analysis agent abandoned: Lens" || ev.(events.Notice).Body != "Restarted too many times to auto-resume." {
		t.Fatal(ev, e)
	}
}
