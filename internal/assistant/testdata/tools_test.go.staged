package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/agentpolicy"
	"otto/internal/agentrun"
	"otto/internal/assistantrepo"
	"otto/internal/auth"
	"otto/internal/automation"
	"otto/internal/channels"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/notifications"
	"otto/internal/orchestrator"
	"otto/internal/personalagents"
	"otto/internal/personalagentsrepo"
	"otto/internal/reportdelivery"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/transcript"
)

func toolsFixture(t *testing.T) (*AgentTools, *Threads, auth.Context, *personalagents.Engine, *personalagents.RunPool, *agentpolicy.Service) {
	t.Helper()
	memories, threads, _, owner := memoriesFixture(t)
	ctx := context.Background()
	home := t.TempDir()
	turns := agentrun.NewService(threads.o.Manager)
	t.Cleanup(func() {
		if e := turns.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(home, "never-execute-runner"), Home: home, Env: privateThreadChildEnv(home), Lifecycle: ctx, Roots: transcript.TranscriptRoots{}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runner.Close)
	delivery, e := reportdelivery.New(ctx, reportdelivery.Options{Store: threads.o.Store, Secrets: secrets.NewFileStore(t.TempDir()), Transports: channels.NewTransports(channels.TransportOptions{})})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(delivery.Close)
	noticeRepo, e := notifications.New(threads.o.Store)
	if e != nil {
		t.Fatal(e)
	}
	noticeService, e := notifications.NewService(noticeRepo, threads.o.Events)
	if e != nil {
		t.Fatal(e)
	}
	notices, e := automation.NewRunNotices(ctx, automation.RunNoticeOptions{Store: threads.o.Store, Notifications: noticeService, Events: threads.o.Events})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(notices.Close)
	policy, e := agentpolicy.New(agentpolicy.Options{Store: threads.o.Store, Events: threads.o.Events, BootID: "private-assistant-tools"})
	if e != nil {
		t.Fatal(e)
	}
	pool := personalagents.NewRunPool(1)
	engine, e := personalagents.NewEngine(ctx, personalagents.EngineOptions{Store: threads.o.Store, Manager: threads.o.Manager, Turns: turns, Contexts: threads.o.Contexts, Orchestrator: orchestrator.NewOrchestrator(runner), Delivery: delivery, Notices: notices, Policy: policy, Events: threads.o.Events, DataDir: threads.o.DataDir, Home: home, LookupEnv: func(string) (string, bool) { return "", false }, Pool: pool})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := engine.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	tasks, _ := NewTasks(threads)
	delegations, e := NewDelegations(tasks, engine, policy)
	if e != nil {
		t.Fatal(e)
	}
	tools, e := NewAgentTools(memories, tasks, delegations)
	if e != nil {
		t.Fatal(e)
	}
	user, e := identity.New(threads.o.Store).Get(ctx, owner)
	if e != nil {
		t.Fatal(e)
	}
	return tools, threads, auth.Context{RealUser: user, EffectiveUser: user}, engine, pool, policy
}
func TestToolSourceManagedBindingAndIncognitoBeforeArguments(t *testing.T) {
	tools, threads, actor, _, _, _ := toolsFixture(t)
	ctx := context.Background()
	own, e := threads.repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: actor.EffectiveUser.ID, Provider: "claude", Incognito: true})
	if e != nil {
		t.Fatal(e)
	}
	other, e := threads.repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: actor.EffectiveUser.ID, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	sessions := sessionsrepo.New(threads.o.Store)
	create := func(thread string) string {
		t.Helper()
		row, e := sessions.Create(ctx, sessionsrepo.NewSession{WorkspaceID: "scratch", Kind: sessionmodel.Agent, Provider: "claude", Title: "private saved session", CWD: t.TempDir(), Meta: wire(map[string]any{"assistant_thread": thread}), CreatedBy: actor.EffectiveUser.ID})
		if e != nil {
			t.Fatal(e)
		}
		return row.ID
	}
	sid := create(own.ID)
	otherSID := create(other.ID)
	actor.ManagedSessionID = &sid
	body := wire(map[string]any{"session_id": otherSID})
	if bound := CallingSession(actor, body); bound == nil || *bound != sid {
		t.Fatal(bound)
	}
	_, e = tools.Run(ctx, actor, "remember", body)
	var d core.Error
	if !errors.As(e, &d) || d.Kind != core.Invalid || d.Detail != "this is an incognito thread: no memory reads or writes" {
		t.Fatal(e)
	}
	_, e = tools.Run(ctx, actor, "unknown", wire(map[string]any{"session_id": "missing"}))
	if !errors.As(e, &d) || d.Kind != core.NotFound {
		t.Fatal("unknown tool precedence", e)
	}
}
func TestToolsOutwardMemoryAndTaskUseActualSharedServices(t *testing.T) {
	tools, threads, actor, _, _, _ := toolsFixture(t)
	ctx := context.Background()
	raw, e := tools.Run(ctx, actor, "remember", json.RawMessage(`{"text":" private preference ","tags":["one"]}`))
	if e != nil {
		t.Fatal(e)
	}
	var remembered struct {
		Memory  AssistantMemory
		Pending bool
	}
	if e = json.Unmarshal(raw, &remembered); e != nil || remembered.Memory.Text != "private preference" || remembered.Pending {
		t.Fatal(string(raw), e)
	}
	raw, e = tools.Run(ctx, actor, "recall", json.RawMessage(`{"k":1.0}`))
	if e != nil {
		t.Fatal(e)
	}
	var recalled struct {
		Profile  string
		Memories []AssistantMemory
	}
	if e = json.Unmarshal(raw, &recalled); e != nil || len(recalled.Memories) != 1 {
		t.Fatal(string(raw), e)
	}
	raw, e = tools.Run(ctx, actor, "task", json.RawMessage(`{"title":" private task "}`))
	if e != nil {
		t.Fatal(e)
	}
	var task assistantrepo.Task
	if e = json.Unmarshal(raw, &task); e != nil || task.ThreadID != nil || task.State != "running" || task.Title != "private task" {
		t.Fatal(string(raw), e)
	}
	var turns int
	if e = threads.o.Store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM assistant_turns").Scan(&turns); e != nil || turns != 0 {
		t.Fatal("outward tool fabricated thread chip", turns, e)
	}
}
func TestDelegationActualCapturedEngineQueueAndTaskBinding(t *testing.T) {
	tools, threads, actor, engine, pool, _ := toolsFixture(t)
	ctx := context.Background()
	release, e := pool.Acquire(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	repo := personalagentsrepo.New(threads.o.Store)
	input := personalagentsrepo.NewPersonalAgentDefaults("scratch", "Actual queue")
	input.CreatedBy = &actor.EffectiveUser.ID
	agent, e := repo.Create(ctx, input)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := tools.Run(ctx, actor, "delegate", wire(map[string]any{"agent": agent.ID, "directive": "private bounded queue"}))
	if e != nil {
		t.Fatal(e)
	}
	var task assistantrepo.Task
	if e = json.Unmarshal(raw, &task); e != nil || task.Kind != "delegation" || task.State != "running" || task.AgentRunID == nil {
		t.Fatal(string(raw), e)
	}
	run, e := repo.GetRun(ctx, *task.AgentRunID)
	if e != nil || run.AgentID != agent.ID || run.Status != "running" {
		t.Fatal(run, e)
	}
	if e = engine.Close(ctx); e != nil {
		t.Fatal(e)
	}
	run, e = repo.GetRun(ctx, run.ID)
	if e != nil || run.Status != "canceled" || run.SessionID != nil {
		t.Fatal("queued directive reached process", run, e)
	}
	if personalagents.AgentInFlight(agent.ID) {
		t.Fatal("claim leaked")
	}
}

func TestAgentToolCatalogAndImmutableEmptyBinding(t *testing.T) {
	names := AgentToolNames()
	if len(names) != 8 {
		t.Fatal(names)
	}
	seen := map[string]bool{}
	for _, entry := range names {
		if seen[entry.MCP] || !strings.HasPrefix(entry.MCP, "assistant_") || strings.Contains(entry.Segment, "/") {
			t.Fatal(entry)
		}
		seen[entry.MCP] = true
	}
	names[0].Segment = "corrupted"
	if AgentToolNames()[0].Segment != "remember" {
		t.Fatal("catalog storage escaped")
	}
	empty := ""
	actor := auth.Context{ManagedSessionID: &empty}
	if got := CallingSession(actor, json.RawMessage(`{"session_id":"other"}`)); got == nil || *got != "" {
		t.Fatal(got)
	}
	if got := CallingSession(auth.Context{}, json.RawMessage(`{"SESSION_ID":"other"}`)); got != nil {
		t.Fatal("body keys case folded", got)
	}
}
