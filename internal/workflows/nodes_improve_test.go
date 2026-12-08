package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/improve"
	"otto/internal/orchestrator"
	"otto/internal/transcript"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestWorkflowImproveProvidersFollowSourceArrayPrecedence(t *testing.T) {
	for _, c := range []struct {
		raw  string
		want []string
	}{
		{`{}`, []string{}},
		{`{"provider":" claude "}`, []string{" claude "}},
		{`{"providers":[],"provider":"codex"}`, []string{}},
		{`{"providers":null,"provider":"codex"}`, []string{"codex"}},
		{`{"providers":[" claude ",null,1," ","codex"],"provider":"ignored"}`, []string{" claude ", "codex"}},
		{`{"providers":"claude,codex","provider":" \t "}`, []string{}},
	} {
		if got := WorkflowImproveProviders(json.RawMessage(c.raw)); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%s: %#v != %#v", c.raw, got, c.want)
		}
	}
}
func TestWorkflowImproveReplyProjectsOnlySourceOfferFields(t *testing.T) {
	raw, logs := workflowImproveReply("run", "summary", []improve.Edit{{ID: "edit", Target: improve.Memory, TargetRef: "MEMORY.md", Kind: improve.Modify, Risk: improve.Low, Rationale: strings.Repeat("界", 60), TargetPath: "private", AfterContent: "never-publish", Status: improve.EditApplied}})
	var out struct {
		RunID   string                       `json:"run_id"`
		Summary string                       `json:"summary"`
		Offered int                          `json:"offered"`
		Edits   []map[string]json.RawMessage `json:"edits"`
	}
	if e := json.Unmarshal(raw, &out); e != nil {
		t.Fatal(e)
	}
	if out.RunID != "run" || out.Summary != "summary" || out.Offered != 1 || len(out.Edits[0]) != 6 {
		t.Fatal(string(raw))
	}
	if strings.Contains(string(raw), "never-publish") || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "applied") {
		t.Fatal(string(raw))
	}
	if len(logs) != 2 || logs[0] != "self_improve: offered 1 improvement(s) — none applied (run run)" || logs[1] != "  offer: [low] MEMORY.md — "+strings.Repeat("界", 53)+"…" {
		t.Fatal(logs)
	}
	raw, _ = workflowImproveReply("r", "", nil)
	if string(raw) != `{"run_id":"r","summary":"","offered":0,"edits":[]}` {
		t.Fatal(string(raw))
	}
}
func workflowImproveEngine(t *testing.T, s *Service, store *Store) *improve.Engine {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	root := t.TempDir()
	if _, e := store.db.Writer.Exec(`UPDATE workspaces SET root_path=? WHERE id='w'`, root); e != nil {
		t.Fatal(e)
	}
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(home, "must-not-exist"), Home: home, Lifecycle: ctx})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runner.Close)
	producer, e := improve.NewRealProposalProducer(orchestrator.NewOrchestrator(runner))
	if e != nil {
		t.Fatal(e)
	}
	feedback, e := improve.NewFeedbackService(improve.FeedbackOptions{Store: store.db, Events: s.o.Events, Home: home, LibraryRoot: t.TempDir(), Producer: producer})
	if e != nil {
		t.Fatal(e)
	}
	engine, e := improve.NewEngine(ctx, improve.EngineOptions{Feedback: feedback, Roots: transcript.RootsEnv{Isolated: true}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { engine.Close(context.Background()) })
	return engine
}
func TestWorkflowImproveActualNoEvidenceAndClosedAdmission(t *testing.T) {
	s, store, _, _ := workflowService(t)
	engine := workflowImproveEngine(t, s, store)
	options := s.o
	options.Improve = engine
	child, e := NewService(options)
	if e != nil {
		t.Fatal(e)
	}
	defer child.Close()
	graph := Graph{Nodes: []Node{{ID: "learn", Kind: "self_improve", Params: json.RawMessage(`{"autonomy":"auto","providers":["must-not-start"]}`)}}}
	wf, e := store.Create(context.Background(), "w", "Improve", "", "", graph, "u")
	if e != nil {
		t.Fatal(e)
	}
	started, e := child.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	row := awaitWorkflow(t, store, started.ID)
	if row.Status != RunSuccess {
		t.Fatal(row)
	}
	var out struct {
		RunID   string `json:"run_id"`
		Summary string `json:"summary"`
		Offered int    `json:"offered"`
	}
	if e = json.Unmarshal(row.Nodes[0].Output, &out); e != nil {
		t.Fatal(e)
	}
	actual, e := engine.GetRun(context.Background(), out.RunID)
	if e != nil {
		t.Fatal(e)
	}
	if actual.Trigger != improve.TriggerManual || actual.Status != improve.RunSkipped || actual.Applied != 0 || actual.Pending != 0 || out.Offered != 0 || out.Summary != "no sessions in window" {
		t.Fatal(actual, out)
	}
	if e = engine.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	started, e = child.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	row = awaitWorkflow(t, store, started.ID)
	if row.Status != RunError || row.Nodes[0].Error == nil || !strings.Contains(*row.Nodes[0].Error, "self_improve: create run: improvement engine closed") {
		t.Fatal(row)
	}
}
func TestWorkflowImproveRejectsForeignAuthority(t *testing.T) {
	s, store, _, _ := workflowService(t)
	foreign, other, _, _ := workflowService(t)
	options := s.o
	options.Improve = workflowImproveEngine(t, foreign, other)
	if got, e := NewService(options); e == nil {
		got.Close()
		t.Fatal("foreign Improve authority accepted")
	}
	options = s.o
	options.Improve = &improve.Engine{}
	if got, e := NewService(options); e == nil {
		got.Close()
		t.Fatal("uninitialized Improve authority accepted")
	}
	_ = store
}
