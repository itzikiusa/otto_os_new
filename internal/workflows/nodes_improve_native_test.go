package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/improve"
	"otto/internal/orchestrator"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This test-binary reexec is an actual private provider process. It only emits
// provider protocol bytes; all run/edit persistence and file policy is real.
func TestWorkflowImproveProviderProcess(t *testing.T) {
	marker := -1
	for i, a := range os.Args {
		if a == "--otto-owned-improve-fixture" {
			marker = i
			break
		}
	}
	if marker < 0 {
		return
	}
	if len(os.Args) < marker+4 {
		os.Exit(71)
	}
	response, calls := os.Args[marker+1], os.Args[marker+2]
	args := os.Args[marker+3:]
	cwd, _ := os.Getwd()
	raw, e := json.Marshal(struct {
		Args []string
		CWD  string
	}{args, cwd})
	if e != nil {
		os.Exit(72)
	}
	if e = os.WriteFile(calls, raw, 0600); e != nil {
		os.Exit(73)
	}
	raw, e = os.ReadFile(response)
	if e != nil {
		os.Exit(74)
	}
	if string(raw) == "block" {
		for {
			time.Sleep(time.Hour)
		}
	}
	fmt.Print(string(raw))
	os.Exit(0)
}
func workflowImprovePrivateProvider(t *testing.T, response string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	data, calls, program := filepath.Join(dir, "reply.json"), filepath.Join(dir, "calls.json"), filepath.Join(dir, "owned-provider")
	if e = os.WriteFile(data, []byte(response), 0600); e != nil {
		t.Fatal(e)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	script := "#!/bin/sh\nexec " + quote(exe) + " -test.run=^TestWorkflowImproveProviderProcess$ -- --otto-owned-improve-fixture " + quote(data) + " " + quote(calls) + " \"$@\"\n"
	if e = os.WriteFile(program, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	return program, calls
}
func workflowImprovePrivateEvidence(t *testing.T, s *Service, store *Store, provider string) (*improve.Engine, string, string) {
	t.Helper()
	ctx := context.Background()
	home, root := t.TempDir(), t.TempDir()
	if _, e := store.db.Writer.Exec(`UPDATE workspaces SET root_path=?,settings_json='{"self_improvement":{"enabled":true,"autonomy":"auto","providers":["must-not-fallback"]}}' WHERE id='w'`, root); e != nil {
		t.Fatal(e)
	}
	target := filepath.Join(root, ".claude", "skills", "source-learning", "SKILL.md")
	if e := os.MkdirAll(filepath.Dir(target), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(target, []byte("original private instructions"), 0600); e != nil {
		t.Fatal(e)
	}
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(home, "must-not-start-Claude"), Home: home, Lifecycle: ctx})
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
	t.Cleanup(func() { engine.Close(ctx) })
	session, e := sessionsrepo.New(store.db).Create(ctx, sessionsrepo.NewSession{WorkspaceID: "w", Kind: sessionmodel.Agent, Provider: "agy", Title: "Owned learning evidence", CWD: root, CreatedBy: "u", Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	_, e = activityrepo.New(store.db).AppendTrail(ctx, activityrepo.NewTrail{SessionID: session.ID, WorkspaceID: "w", Source: activitymodel.TrailSource("user"), Kind: activitymodel.TrailKind("note"), Level: activitymodel.TrailLevel("info"), Summary: "Owned correction: keep the original skill until human approval"})
	if e != nil {
		t.Fatal(e)
	}
	return engine, target, root
}
func TestWorkflowImproveActualProviderOffersRemainPendingDespiteAuto(t *testing.T) {
	if os.Getenv("OTTO_WORKFLOW_IMPROVE_NATIVE") != "1" {
		t.Skip("coordinator-only actual private provider fixture")
	}
	response := `{"run_summary":"private learned proposal","edits":[{"id":"private","target_type":"skill","target_ref":"source-learning","kind":"modify","risk":"low","rationale":"Preserve source approval","evidence":["owned correction"],"patch":{"before":"original private instructions","after":"must remain pending"}}]}`
	program, calls := workflowImprovePrivateProvider(t, response)
	s, store, _, _ := workflowService(t)
	engine, target, root := workflowImprovePrivateEvidence(t, s, store, program)
	options := s.o
	options.Improve = engine
	child, e := NewService(options)
	if e != nil {
		t.Fatal(e)
	}
	defer child.Close()
	params := encodeRaw(map[string]any{"providers": []string{program}, "provider": "must-not-fallback", "autonomy": "auto"})
	wf, e := store.Create(context.Background(), "w", "Private improve", "", "", Graph{Nodes: []Node{{ID: "learn", Kind: "self_improve", Params: params}}}, "u")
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
		RunID   string                       `json:"run_id"`
		Summary string                       `json:"summary"`
		Offered int                          `json:"offered"`
		Edits   []map[string]json.RawMessage `json:"edits"`
	}
	if e = json.Unmarshal(row.Nodes[0].Output, &out); e != nil {
		t.Fatal(e)
	}
	actual, e := engine.GetRun(context.Background(), out.RunID)
	if e != nil {
		t.Fatal(e)
	}
	edits, e := engine.ListEditsByRun(context.Background(), out.RunID)
	if e != nil {
		t.Fatal(e)
	}
	if actual.Status != improve.RunDone || actual.Trigger != improve.TriggerManual || actual.SessionsReviewed != 1 || actual.Applied != 0 || actual.Pending != 1 || out.Offered != 1 || len(edits) != 1 || edits[0].Status != improve.EditPending || edits[0].AppliedAt != nil || len(out.Edits[0]) != 6 || !strings.Contains(out.Summary, "private learned proposal") {
		t.Fatal(actual, out, edits)
	}
	body, e := os.ReadFile(target)
	if e != nil || string(body) != "original private instructions" {
		t.Fatal("source skill was applied", string(body), e)
	}
	body, e = os.ReadFile(calls)
	if e != nil {
		t.Fatal(e)
	}
	var called struct {
		Args []string
		CWD  string
	}
	if e = json.Unmarshal(body, &called); e != nil {
		t.Fatal(e)
	}
	if called.CWD != root || len(called.Args) != 4 || called.Args[0] != "-p" || called.Args[1] != "--dangerously-skip-permissions" || called.Args[2] != "--" || !strings.Contains(called.Args[3], "Owned correction") {
		t.Fatal(called)
	}
}
