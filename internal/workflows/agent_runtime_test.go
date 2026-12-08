package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"strings"
	"testing"
	"time"
)

func TestAgentHostRequiresActualDependencies(t *testing.T) {
	s, _, _, _ := workflowService(t)
	o := s.o
	o.Agents = &AgentHost{}
	if child, e := NewService(o); e == nil {
		child.Close()
		t.Fatal("incomplete agent host admitted")
	}
}

func TestAgentNodeWithoutHostIsExplicitlyUnavailable(t *testing.T) {
	clock := newFakeClock()
	s, store := clockService(t, clock, 1, fixtureBudgetRows{})
	wf, e := store.Create(context.Background(), "w", "Agent", "", "", Graph{Nodes: []Node{{ID: "agent", Kind: "agent_prompt", Params: json.RawMessage(`{"prompt":"private request"}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	for attempt, duration := range []time.Duration{2 * time.Second, 4 * time.Second} {
		eventually(t, func() bool { return clock.hasTimer(duration) })
		pending, err := store.GetRun(context.Background(), r.ID)
		if err != nil || pending.Status != RunRunning || len(pending.Nodes) != 1 || pending.Nodes[0].Attempts == nil || *pending.Nodes[0].Attempts != uint32(attempt+1) {
			t.Fatal("attempt must persist before its unchanged backoff", pending, err)
		}
		want := []string{"↻ retry 2/3 in 2s", "↻ retry 3/3 in 4s"}[attempt]
		if !strings.Contains(strings.Join(pending.Nodes[0].Logs, "\n"), want) {
			t.Fatal("retry record missing before timer", pending.Nodes[0].Logs)
		}
		clock.advance(duration - time.Nanosecond)
		if !clock.hasTimer(time.Nanosecond) {
			t.Fatal("retry fired before the source backoff boundary")
		}
		clock.advance(time.Nanosecond)
	}
	got := awaitWorkflow(t, store, r.ID)
	if got.Nodes[0].Attempts == nil || *got.Nodes[0].Attempts != 3 {
		t.Fatal("source retry count changed", got)
	}
	if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "actual managed agent host unavailable") {
		t.Fatal(got)
	}
}

func TestAgentStopPolicyPreservesInteractiveAndKeepSession(t *testing.T) {
	if agentStopWanted(Node{Kind: "review_run"}) || agentStopWanted(Node{Kind: "agent_prompt", Params: json.RawMessage(`{"keep_session":true}`)}) {
		t.Fatal("source owned optout ignored")
	}
	if !agentStopWanted(Node{Kind: "agent_prompt", Params: json.RawMessage(`{"keep_session":"true"}`)}) {
		t.Fatal("wrong type became optout")
	}
}

func TestAgentOutputRetainsSourceUnsignedRefsAndNullOmission(t *testing.T) {
	got := agentOutput("actual reply", "sid", "/private", json.RawMessage(`{"repo_id":18446744073709551615,"base":null,"repos":[{"id":18446744073709551614}],"pr_branch":"topic"}`))
	if !strings.Contains(string(got), `"repo_id":18446744073709551615`) || !strings.Contains(string(got), `"id":18446744073709551614`) || strings.Contains(string(got), `"base"`) || !strings.Contains(string(got), `"reply":"actual reply"`) {
		t.Fatal(string(got))
	}
}

func TestAgentStopIgnoresMissingAndUnrelatedActualSessionRows(t *testing.T) {
	s, store, _, _ := workflowService(t)
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	repo := sessionsrepo.New(store.db)
	s.o.Agents = &AgentHost{Manager: sessionmanager.New(repo, s.o.Events, registry, sessionmanager.Options{Home: t.TempDir(), DataDir: t.TempDir(), Isolated: true}), Providers: registry}
	if logs := s.stopAgentSession(context.Background(), "missing", "run"); len(logs) != 0 {
		t.Fatal("source missing session stop must be silent", logs)
	}
	for _, raw := range []string{`{"source":"interactive","run_id":"run"}`, `{"source":"workflow","run_id":"another"}`} {
		row, e := repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: "w", Kind: sessionmodel.Agent, Provider: "fixture", Title: "private row only", CWD: "/fixture", CreatedBy: "u", Meta: json.RawMessage(raw)})
		if e != nil {
			t.Fatal(e)
		}
		if logs := s.stopAgentSession(context.Background(), row.ID, "run"); len(logs) != 0 {
			t.Fatal(logs)
		}
		after, e := repo.Get(context.Background(), row.ID)
		if e != nil || after.Status != row.Status {
			t.Fatal("unrelated row changed", row, after, e)
		}
	}
}
