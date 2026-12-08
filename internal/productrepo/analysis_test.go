package productrepo

import (
	"context"
	"testing"
)

func TestSourceAnalysisAgentSessionIDRoundTrips(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	a, e := r.CreateAnalysis(ctx, NewAnalysis{StoryID: "story", Status: "running", CreatedBy: "user"})
	if e != nil {
		t.Fatal(e)
	}
	in := NewAnalysisAgent{AnalysisID: a.ID, Name: "PO Overview · claude", Skill: "po-story-overview", Provider: "claude", Status: "running"}
	ag, e := r.AddAnalysisAgent(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	if ag.SessionID != nil {
		t.Fatal(ag)
	}
	sid := "session"
	if e = r.SetAgentSession(ctx, ag.ID, sid); e != nil {
		t.Fatal(e)
	}
	list, e := r.ListAnalysisAgents(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 1 {
		t.Fatal(list)
	}
	if list[0].SessionID == nil || *list[0].SessionID != sid {
		t.Fatal(list)
	}
	in.Name = "Architecture · codex"
	in.Skill = "story-architecture-overview"
	in.Provider = "codex"
	in.SessionID = ptr("other")
	ag, e = r.AddAnalysisAgent(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	if ag.SessionID == nil {
		t.Fatal(ag)
	}
}
func TestAnalysisTerminalPreservationAndUnfinishedSourcePredicates(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	a, e := r.CreateAnalysis(ctx, NewAnalysis{StoryID: "s", Status: "running"})
	if e != nil || a.Summary != "" || a.FinishedAt != nil {
		t.Fatal(a, e)
	}
	if e = r.SetAnalysisStatus(ctx, a.ID, "done", ptr("summary"), true); e != nil {
		t.Fatal(e)
	}
	before, e := r.GetAnalysis(ctx, a.ID)
	if e != nil || before.FinishedAt == nil {
		t.Fatal(before, e)
	}
	if e = r.SetAnalysisStatus(ctx, a.ID, "running", nil, false); e != nil {
		t.Fatal(e)
	}
	after, e := r.GetAnalysis(ctx, a.ID)
	if e != nil || after.Summary != "summary" || after.FinishedAt == nil || !after.FinishedAt.Equal(*before.FinishedAt) || !after.CreatedAt.Equal(a.CreatedAt) {
		t.Fatal(after, e)
	}
	for _, status := range []string{"waiting", "running", "done", "pending"} {
		if _, e = r.AddAnalysisAgent(ctx, NewAnalysisAgent{AnalysisID: a.ID, Name: status, Status: status}); e != nil {
			t.Fatal(e)
		}
	}
	list, e := r.ListUnfinishedAgents(ctx)
	if e != nil || len(list) != 2 || list[0].Name != "waiting" || list[1].Name != "running" {
		t.Fatal(list, e)
	}
	id := list[0].ID
	if e = r.BumpResumeCount(ctx, id); e != nil {
		t.Fatal(e)
	}
	if e = r.SetAgentStatus(ctx, id, "done", ptr("{}"), ptr("kept"), true); e != nil {
		t.Fatal(e)
	}
	ag, e := r.GetAnalysisAgent(ctx, id)
	if e != nil || ag.ResumeCount != 1 || ag.StartedAt != nil || ag.FinishedAt == nil {
		t.Fatal(ag, e)
	}
	if e = r.SetAgentStatus(ctx, id, "waiting", nil, nil, false); e != nil {
		t.Fatal(e)
	}
	v, e := r.GetAnalysisAgent(ctx, id)
	if e != nil || v.FindingsJSON == nil || *v.FindingsJSON != "{}" || v.Error == nil || *v.Error != "kept" || v.FinishedAt == nil || !v.FinishedAt.Equal(*ag.FinishedAt) {
		t.Fatal(v, e)
	}
	running, e := r.ListRunningAnalyses(ctx)
	if e != nil || len(running) != 1 {
		t.Fatal(running, e)
	}
	analyses, e := r.ListAnalyses(ctx, "s")
	if e != nil || len(analyses) != 1 {
		t.Fatal(analyses, e)
	}
}
