package product

import (
	"context"
	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/productrepo"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

func TestAnalysisMergeRetainsCompletionOrderAndEmptyPlaceholder(t *testing.T) {
	done := []agentrun.IndexedResult[lensDone]{{Index: 4, Value: lensDone{Findings: Findings{Summary: "second", OpenQuestions: []FoundQuestion{{Text: "Q"}}, SuggestedLearnings: []FoundLearning{{Title: "L"}}}}}, {Index: 0, Value: lensDone{Findings: Findings{Summary: "", OpenQuestions: []FoundQuestion{{Text: "Q"}}}}}, {Index: 3, Value: lensDone{Findings: Findings{Summary: "first"}}}}
	v := mergeLensFindings(done)
	if v.Summary != "second | first" || len(v.Questions) != 2 || len(v.SuggestedLearnings) != 1 || len(v.Risks) != 0 {
		t.Fatalf("source fallback %+v", v)
	}
	if got := mergeLensFindings(nil); got.Summary != "(no agent summaries available)" {
		t.Fatal(got)
	}
}
func TestAnalysisPersistsDedupeInactiveLearningAndSourceWriteOrder(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Original", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	a, e := o.Repository.CreateAnalysis(ctx, productrepo.NewAnalysis{StoryID: story.ID, Status: "running", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	_, e = o.Repository.CreateQuestion(ctx, productrepo.NewQuestion{StoryID: story.ID, Text: " Existing ", Category: "scope", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	sub := o.Events.Subscribe()
	defer sub.Close()
	out := agentrun.FanoutOutcome[lensDone, SummaryFindings]{Reviewers: []agentrun.IndexedResult[lensDone]{{Value: lensDone{Findings: Findings{Summary: "lens fallback"}}}}, Summary: agentrun.Summary[SummaryFindings]{Value: SummaryFindings{Summary: " \n", Questions: []FoundQuestion{{Text: "existing"}, {Text: " New? ", Rationale: "why", Category: "data"}, {Text: "new?"}, {Text: " \n"}}, SuggestedLearnings: []FoundLearning{{Kind: "rule", Title: " ", Body: "omit"}, {Kind: "rule", Title: " Review me ", Body: "Human first"}}}}}
	r.persistAnalysis(ctx, "ws", story, a.ID, 2, true, out)
	got, e := o.Repository.GetAnalysis(ctx, a.ID)
	if e != nil || got.Status != "partial" || got.Summary != "lens fallback" || got.FinishedAt == nil {
		t.Fatalf("analysis %+v %v", got, e)
	}
	qs, e := o.Repository.ListQuestions(ctx, story.ID)
	if e != nil || len(qs) != 2 {
		t.Fatal(qs, e)
	}
	found := false
	for _, q := range qs {
		if q.Text == " New? " {
			found = q.AnalysisID != nil && *q.AnalysisID == a.ID && q.Rationale == "why" && q.Category == "data" && q.CreatedBy == "owner"
		}
	}
	if !found {
		t.Fatalf("question lost provenance %+v", qs)
	}
	ls, e := o.Repository.ListLearnings(ctx, false)
	if e != nil || len(ls) != 1 || ls[0].Active || ls[0].Title != " Review me " || ls[0].Body != "Human first" || ls[0].SourceStoryID == nil || *ls[0].SourceStoryID != story.ID {
		t.Fatalf("inactive learning %+v %v", ls, e)
	}
	if active, e := o.Repository.ListLearnings(ctx, true); e != nil || len(active) != 0 {
		t.Fatal(active, e)
	}
	current, e := o.Repository.GetStory(ctx, story.ID)
	if e != nil || current.Stage != "analyzed" || current.Title != "Original" {
		t.Fatal(current, e)
	}
	ev, e := sub.TryRecv()
	if e != nil || ev.(events.ProductChanged).Section != "analysis" || ev.(events.ProductChanged).Status != "partial" {
		t.Fatal(ev, e)
	}
	history, e := o.Repository.ListEvents(ctx, story.ID, ptr("analysis"))
	if e != nil || len(history) != 1 || history[0].Summary != "analysis completed: 2 lens agent(s), 1 new question(s)" || history[0].Kind != "analyzed" {
		t.Fatal(history, e)
	}
}
func TestAnalysisFailedQuestionInsertIsSeenAndIndependentWritesContinue(t *testing.T) {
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
	if _, e = o.Store.Writer.Exec(`CREATE TRIGGER reject_owned_question BEFORE INSERT ON product_questions BEGIN SELECT RAISE(ABORT,'owned question failure'); END`); e != nil {
		t.Fatal(e)
	}
	summary := SummaryFindings{Summary: " summary ", Questions: []FoundQuestion{{Text: "Q"}, {Text: "q"}}}
	r.persistAnalysis(ctx, "ws", story, a.ID, 0, false, agentrun.FanoutOutcome[lensDone, SummaryFindings]{Summary: agentrun.Summary[SummaryFindings]{Value: summary}})
	got, e := o.Repository.GetAnalysis(ctx, a.ID)
	if e != nil || got.Status != "done" || got.Summary != " summary " {
		t.Fatal(got, e)
	}
	history, e := o.Repository.ListEvents(ctx, story.ID, ptr("analysis"))
	if e != nil || len(history) != 1 || history[0].Summary != "analysis completed: 0 lens agent(s), 0 new question(s)" {
		t.Fatal(history, e)
	}
}

func TestAnalysisQuestionDedupUsesFullUnicodeLowercase(t *testing.T) {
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
	n := r.createAnalysisQuestions(ctx, story, a.ID, SummaryFindings{Questions: []FoundQuestion{{Text: "İ?"}, {Text: "i\u0307?"}}})
	if n != 1 {
		t.Fatalf("Rust full lowercase dedupe: %d", n)
	}
}

func TestAnalysisActualEmptyFanoutClosesSummarizerRowWithoutSession(t *testing.T) {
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
	if e = r.RunAnalysis(ctx, AnalysisRequest{Workspace: workspaces.Workspace{ID: "ws"}, UserID: "owner", StoryID: story.ID, AnalysisID: a.ID, SummarizerProvider: "fixture", CWD: r.options.TempDir}); e != nil {
		t.Fatal(e)
	}
	rows, e := o.Repository.ListAnalysisAgents(ctx, a.ID)
	if e != nil || len(rows) != 1 || rows[0].Name != SummarizerNamePrefix+"fixture" || rows[0].Status != "error" || rows[0].SessionID != nil || rows[0].Error == nil || *rows[0].Error != "no successful lens outputs to consolidate" {
		t.Fatalf("summarizer %+v %v", rows, e)
	}
	got, e := o.Repository.GetAnalysis(ctx, a.ID)
	if e != nil || got.Status != "done" || got.Summary != "(no agent summaries available)" {
		t.Fatal(got, e)
	}
	if current, e := o.Manager.ListByWorkspace(ctx, "ws"); e != nil || len(current) != 0 {
		t.Fatal("empty fanout spawned a provider", current, e)
	}
}
func TestAnalysisMissingStoryClosesAnalysisBeforeAnyAgent(t *testing.T) {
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
	if e = r.RunAnalysis(ctx, AnalysisRequest{StoryID: "missing", AnalysisID: a.ID}); e != nil {
		t.Fatal(e)
	}
	got, e := o.Repository.GetAnalysis(ctx, a.ID)
	if e != nil || got.Status != "error" || got.Summary != "failed to load story" || got.FinishedAt == nil {
		t.Fatal(got, e)
	}
}
func TestAnalysisLensTerminalBranchesPreserveSupersededAndStoppedRows(t *testing.T) {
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
	for _, tc := range []struct {
		name            string
		result          LensRunResult
		status, problem string
		notice          bool
	}{
		{"superseded", LensRunResult{Errored: true, Reason: ptr("superseded")}, "running", "", false},
		{"stopped", LensRunResult{Errored: true, Reason: ptr("stopped")}, "error", "stopped by user", false},
		{"exit", LensRunResult{Errored: true, Reason: ptr("exited")}, "error", "agent failed after 3 attempts (exited)", true},
		{"start", LensRunResult{Errored: true}, "error", "session produced no output (timeout/exit/start failure)", true},
		{"invalid", LensRunResult{Raw: ptr("ébad")}, "error", "could not parse Findings JSON from agent output (len=5)", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row, e := o.Repository.AddAnalysisAgent(ctx, productrepo.NewAnalysisAgent{AnalysisID: a.ID, Name: "L", Status: "running"})
			if e != nil {
				t.Fatal(e)
			}
			sub := o.Events.Subscribe()
			defer sub.Close()
			_, e = r.finishAnalysisLens(ctx, row.ID, AgentSpec{Name: "L", Provider: "fixture"}, tc.result)
			if e == nil {
				t.Fatal("failure accepted")
			}
			got, e := o.Repository.GetAnalysisAgent(ctx, row.ID)
			if e != nil || got.Status != tc.status {
				t.Fatal(got, e)
			}
			if tc.problem != "" && (got.Error == nil || *got.Error != tc.problem) {
				t.Fatal(got)
			}
			ev, e := sub.TryRecv()
			if tc.notice {
				if e != nil || ev.(events.Notice).Body != tc.problem {
					t.Fatal(ev, e)
				}
			} else if e == nil {
				t.Fatal("stopped/superseded published notice", ev)
			}
		})
	}
}
func TestAnalysisCanonicalFindingsEmitsSourceEmptyVectorsAndRawUnicode(t *testing.T) {
	raw := findingsJSON(Findings{Summary: "<é>"})
	if strings.Contains(raw, `\u003c`) || strings.Contains(raw, `:null`) {
		t.Fatal(raw)
	}
	if !strings.Contains(raw, `"summary":"<é>"`) {
		t.Fatal(raw)
	}
}

func TestAnalysisLensSuccessAndStoppedSummarizerPreserveActualRows(t *testing.T) {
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
	row, e := o.Repository.AddAnalysisAgent(ctx, productrepo.NewAnalysisAgent{AnalysisID: a.ID, Name: "L", Status: "running"})
	if e != nil {
		t.Fatal(e)
	}
	raw := `{"summary":"<é>","related_repos":[],"functionalities":[],"integration_points":[],"risks":[],"open_questions":[{"text":"Q","rationale":"why","category":"scope"}],"suggested_learnings":[{"kind":"rule","title":"L","body":"B"}]}`
	done, e := r.finishAnalysisLens(ctx, row.ID, AgentSpec{Name: "L", Provider: "fixture"}, LensRunResult{Raw: &raw})
	if e != nil || done.Name != "L" || done.Provider != "fixture" || !strings.Contains(done.FindingsJSON, `"open_questions":[{"category":"scope","rationale":"why","text":"Q"}]`) {
		t.Fatal(done, e)
	}
	got, e := o.Repository.GetAnalysisAgent(ctx, row.ID)
	if e != nil || got.Status != "done" || got.FindingsJSON == nil || *got.FindingsJSON != done.FindingsJSON || got.Error != nil || got.FinishedAt == nil {
		t.Fatal(got, e)
	}
	s := analysisSummarizer{runtime: r, request: AnalysisRequest{AnalysisID: a.ID, SummarizerProvider: "fixture"}}
	defer s.close()
	s.onState(ctx, agentrun.Slot{Kind: agentrun.SummarizerSlot}, agentrun.SlotState{Kind: agentrun.SlotRunning})
	if s.row == nil {
		t.Fatal("summary row absent")
	}
	stopped := "stopped by user"
	if e = o.Repository.SetAgentStatus(ctx, *s.row, "error", nil, &stopped, true); e != nil {
		t.Fatal(e)
	}
	_, e = s.run(ctx, []agentrun.IndexedResult[lensDone]{{Value: done}})
	if e == nil || e.Error() != summarizerStopped {
		t.Fatal(e)
	}
	s.onState(ctx, agentrun.Slot{Kind: agentrun.SummarizerSlot}, agentrun.SlotState{Kind: agentrun.SlotFailed, Error: e})
	got, e = o.Repository.GetAnalysisAgent(ctx, *s.row)
	if e != nil || got.Error == nil || *got.Error != stopped || got.Status != "error" || got.SessionID != nil {
		t.Fatal(got, e)
	}
}
