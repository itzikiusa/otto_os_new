package product

import (
	"context"
	"encoding/json"
	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/productrepo"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func agentHostFixture(t *testing.T) (AgentHostOptions, *AgentHost, string) {
	t.Helper()
	db, e := featureTemplate.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	home := t.TempDir()
	m := sessionmanager.New(sessionsrepo.New(db), bus, nil, sessionmanager.Options{Home: home, DataDir: t.TempDir(), Isolated: true})
	turns := agentrun.NewService(m)
	t.Cleanup(func() {
		turns.Close(context.Background())
		m.ShutdownAll(context.Background())
		bus.Close()
		db.Close()
	})
	o := AgentHostOptions{Store: db, Repository: productrepo.New(db), Manager: m, Turns: turns, Events: bus}
	h, e := NewAgentHost(o)
	if e != nil {
		t.Fatal(e)
	}
	return o, h, home
}
func TestAgentHostRequiresActualSameManagerTurnsStoreAndBus(t *testing.T) {
	o, _, _ := agentHostFixture(t)
	foreign, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "other.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close()
	bad := o
	bad.Repository = productrepo.New(foreign)
	if _, e := NewAgentHost(bad); e == nil {
		t.Fatal("foreign Product repository accepted")
	}
	bad = o
	bad.Turns = agentrun.NewService(nil)
	if _, e := NewAgentHost(bad); e == nil {
		t.Fatal("foreign Turns accepted")
	}
	bad = o
	bad.Events, _ = events.NewBus(16)
	defer bad.Events.Close()
	if _, e := NewAgentHost(bad); e == nil {
		t.Fatal("foreign bus accepted")
	}
}
func TestAgentHostPreCanceledRecoveryHasNoSessionOrOrphanRegistration(t *testing.T) {
	o, h, _ := agentHostFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := h.RunAgentWithRecovery(ctx, workspaces.Workspace{ID: "ws"}, "owner", LensRequest{Provider: "claude", AgentID: ptr("agent"), CWD: t.TempDir(), Prompt: "task", OutPath: filepath.Join(t.TempDir(), "result.json"), Timeout: time.Second, Appearance: AnalysisAppearance("claude")})
	if !out.Errored || out.Reason == nil || *out.Reason != "stopped" || out.SessionID != nil {
		t.Fatalf("canceled result %#+v", out)
	}
	if h.AgentCancels().IsLive("agent") {
		t.Fatal("registration orphaned")
	}
	var n int
	if e := o.Store.Reader.QueryRow("SELECT count(*) FROM sessions").Scan(&n); e != nil || n != 0 {
		t.Fatalf("session admitted %d %v", n, e)
	}
}
func TestAgentHostSourceMetaAndStoryCancellationKeys(t *testing.T) {
	raw, e := buildLensSessionMeta(LensRequest{Model: ptr("  claude-model  "), Appearance: AnalysisAppearance("claude"), Work: json.RawMessage(`{"story_id":"s","origin":"product"}`)})
	if e != nil {
		t.Fatal(e)
	}
	var m map[string]any
	if e = json.Unmarshal(raw, &m); e != nil {
		t.Fatal(e)
	}
	if m["source"] != "product-analysis" || m["model"] != "claude-model" || m["work"].(map[string]any)["story_id"] != "s" {
		t.Fatalf("source meta %s", raw)
	}
	raw, e = buildLensSessionMeta(LensRequest{Model: ptr("  "), Appearance: SessionAppearance{Title: "Plan", Source: "product-plan"}})
	if e != nil {
		t.Fatal(e)
	}
	m = nil
	json.Unmarshal(raw, &m)
	if _, ok := m["model"]; ok {
		t.Fatal("blank model retained")
	}
	if _, ok := m["work"]; ok {
		t.Fatal("absent work retained")
	}
	a, b := StoryRunCancelKey("s"), StoryRunCancelKey("s")
	if a == b || !strings.HasPrefix(a, "story:s:") || len(strings.TrimPrefix(a, "story:s:")) != 32 {
		t.Fatalf("source keys %s %s", a, b)
	}
	_, h, _ := agentHostFixture(t)
	g := h.AgentCancels().Register(a)
	defer g.Close()
	other := h.AgentCancels().Register(StoryRunCancelKey("s2"))
	defer other.Close()
	SignalStoryCancels(h.AgentCancels(), "s")
	if !g.IsCancelled() || other.IsCancelled() {
		t.Fatal("story prefix over/under canceled")
	}
}
func TestLensOutcomePreservesFailureAndSuccessShape(t *testing.T) {
	raw, sid := "{}", "sid"
	out := lensResult(agentrun.RunOutcome{Raw: &raw, SessionID: &sid})
	if out.Errored || out.Reason != nil || out.Raw == nil || *out.Raw != raw {
		t.Fatal(out)
	}
	out = lensResult(agentrun.RunOutcome{Reason: agentrun.Stuck, SessionID: &sid})
	if !out.Errored || out.Reason == nil || *out.Reason != "stuck" || out.SessionID == nil {
		t.Fatal(out)
	}
}
