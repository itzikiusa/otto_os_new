package personalagents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/agentpolicy"
	"otto/internal/agentrun"
	"otto/internal/automation"
	"otto/internal/channels"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/notifications"
	"otto/internal/orchestrator"
	"otto/internal/personalagentsrepo"
	"otto/internal/reportdelivery"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func engineFixture(t *testing.T) (*Engine, *personalagentsrepo.Repo, *state.Store, personalagentsrepo.PersonalAgent, *RunPool) {
	t.Helper()
	ctx := context.Background()
	data, home := t.TempDir(), t.TempDir()
	t.Logf("private fixture test_pid=%d started_utc=%s HOME=%q DataDir=%q", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano), home, data)
	store, e := state.Open(ctx, filepath.Join(data, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	user, e := identity.New(store).Create(ctx, "private-agent-engine", "unused-private-hash", "Engine", true)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(store).Create(ctx, "Engine fixture", t.TempDir(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	bus, _ := events.NewBus(128)
	t.Cleanup(bus.Close)
	// Every native command is absent and absolute. The final pre-spawn fence
	// fails this private nonprocess fixture before sandbox/git/PTY effects if
	// a held-admission test ever regresses.
	forbiddenProgram := filepath.Join(data, "never-execute-provider")
	overrides := map[string]meta.ProviderOverride{}
	for _, name := range []string{"claude", "codex", "agy", "shell"} {
		overrides[name] = meta.ProviderOverride{Cmd: forbiddenProgram, Args: []string{}, ResumeArgs: []string{}}
	}
	registry := meta.NewRegistry(overrides, meta.Host{LookupEnv: func(key string) (string, bool) {
		if key == "HOME" || key == "USERPROFILE" {
			return home, true
		}
		if key == "SHELL" {
			return forbiddenProgram, true
		}
		if key == "PATH" {
			return "", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool {
		// Source shell fallback also names the absent private SHELL above;
		// it cannot choose an installed login shell or resolve a provider.
		return false
	}})
	manager := sessionmanager.New(sessionsrepo.New(store), bus, registry, sessionmanager.Options{DataDir: data, Home: home, Isolated: true, IngestBase: "http://127.0.0.1:0",
		PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
			panic("nonprocess fixture reached native creation boundary")
		}),
	})
	turns := agentrun.NewService(manager)
	t.Cleanup(func() { turns.Close(context.Background()) })
	contexts, e := contextengine.New(contextengine.Options{Library: contextengine.NewLibrary(t.TempDir()), ContextRoot: filepath.Join(home, "context"), Env: func(string) (string, bool) { return "", false }})
	if e != nil {
		t.Fatal(e)
	}
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(t.TempDir(), "must-never-execute"), Home: home, Env: privateEngineChildEnv(home), Lifecycle: ctx, Roots: transcript.TranscriptRoots{}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runner.Close)
	delivery, e := reportdelivery.New(ctx, reportdelivery.Options{Store: store, Secrets: secrets.NewFileStore(t.TempDir()), Transports: channels.NewTransports(channels.TransportOptions{})})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(delivery.Close)
	noticesRepo, e := notifications.New(store)
	if e != nil {
		t.Fatal(e)
	}
	noticesService, e := notifications.NewService(noticesRepo, bus)
	if e != nil {
		t.Fatal(e)
	}
	notices, e := automation.NewRunNotices(ctx, automation.RunNoticeOptions{Store: store, Notifications: noticesService, Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(notices.Close)
	pool := NewRunPool(1)
	policy, e := agentpolicy.New(agentpolicy.Options{Store: store, Events: bus, BootID: "private-personal-agent"})
	if e != nil {
		t.Fatal(e)
	}
	engine, e := NewEngine(ctx, EngineOptions{Store: store, Manager: manager, Turns: turns, Contexts: contexts, Orchestrator: orchestrator.NewOrchestrator(runner), Delivery: delivery, Notices: notices, Policy: policy, Events: bus, DataDir: data, Home: home, LookupEnv: func(string) (string, bool) { return "", false }, Pool: pool})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if e := engine.Close(c); e != nil {
			t.Error(e)
		}
	})
	repo := personalagentsrepo.New(store)
	in := personalagentsrepo.NewPersonalAgentDefaults(ws.ID, "Private engine")
	in.CreatedBy = &user.ID
	agent, e := repo.Create(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	return engine, repo, store, agent, pool
}
func waitRun(t *testing.T, repo *personalagentsrepo.Repo, id string) personalagentsrepo.PersonalAgentRun {
	t.Helper()
	deadline := time.After(4 * time.Second)
	for {
		r, e := repo.GetRun(context.Background(), id)
		if e != nil {
			t.Fatal(e)
		}
		if r.Status != "running" {
			return r
		}
		select {
		case <-deadline:
			t.Fatal("run never settled", id)
		case <-time.After(time.Millisecond):
		}
	}
}
func TestEngineRealCapturedAdmissionAndSetupErrorSettles(t *testing.T) {
	s, r, _, agent, _ := engineFixture(t)
	var e error
	agent, e = r.Update(context.Background(), agent.ID, personalagentsrepo.PersonalAgentPatch{CWD: str("relative")})
	if e != nil {
		t.Fatal(e)
	}
	if _, e := s.SpawnDirective(context.Background(), agent, " "); e == nil {
		t.Fatal("empty directive")
	}
	run, e := s.Spawn(context.Background(), agent, nil, "manual")
	if e != nil {
		t.Fatal(e)
	}
	finished := waitRun(t, r, run.ID)
	if finished.Status != "error" || finished.Error == nil || finished.ReportPath != nil || finished.SessionID != nil {
		t.Fatal(finished)
	}
	if e = s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if AgentInFlight(agent.ID) || CancelRun(run.ID) {
		t.Fatal("leaked claim/cancel registration")
	}
	_, e = s.Spawn(context.Background(), agent, nil, "manual")
	if e == nil {
		t.Fatal("close admitted")
	}
}
func TestEngineQueuedStopDoesNotStartSessionAndJoins(t *testing.T) {
	s, r, store, agent, pool := engineFixture(t)
	release, e := pool.Acquire(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	run, e := s.SpawnDirective(context.Background(), agent, "private directive")
	if e != nil {
		t.Fatal(e)
	}
	if !CancelRun(run.ID) {
		t.Fatal("cancel route has no real signal")
	}
	finished := waitRun(t, r, run.ID)
	if finished.Status != "canceled" || finished.SessionID != nil || finished.Error == nil || *finished.Error != "stopped from Otto before it finished" {
		t.Fatal(finished)
	}
	var n int
	if e = store.Reader.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&n); e != nil || n != 0 {
		t.Fatal("queued stop launched session", n, e)
	}
	if e = s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
}
func TestEngineStaleGenerationCannotLaunchAndNoReadProvisioning(t *testing.T) {
	s, r, _, agent, _ := engineFixture(t)
	before, e := s.AgentDirectory(agent)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(before); !os.IsNotExist(e) {
		t.Fatal("resolution provisioned")
	}
	name := "Changed after capture"
	if _, e = r.Update(context.Background(), agent.ID, personalagentsrepo.PersonalAgentPatch{Name: &name}); e != nil {
		t.Fatal(e)
	}
	_, e = s.Spawn(context.Background(), agent, nil, "manual")
	var problem core.Error
	if !errors.As(e, &problem) || problem.Kind != core.Conflict {
		t.Fatal("captured generation bypass", e)
	}
	if AgentInFlight(agent.ID) {
		t.Fatal("failed admit leaked claim")
	}
}

func TestEngineFailedFullFinishFallsBackToRealErrorRow(t *testing.T) {
	s, r, store, agent, _ := engineFixture(t)
	ctx := context.Background()
	run, e := r.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: agent.ID, WorkspaceID: agent.WorkspaceID, Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = store.Writer.Exec(`CREATE TRIGGER private_fail_ok BEFORE UPDATE ON personal_agent_runs WHEN NEW.status='ok' BEGIN SELECT RAISE(ABORT,'private disk fixture'); END`); e != nil {
		t.Fatal(e)
	}
	s.recordFinish(ctx, run.ID, personalagentsrepo.FinishAgentRun{Status: "ok", Summary: "finished"})
	settled, e := r.GetRun(ctx, run.ID)
	if e != nil || settled.Status != "error" || settled.Error == nil || !strings.Contains(*settled.Error, "couldn’t be saved") {
		t.Fatal(settled, e)
	}
}
func TestEngineScheduledSetupFailureSettlesOnlyCapturedCursor(t *testing.T) {
	s, r, _, agent, _ := engineFixture(t)
	ctx := context.Background()
	var e error
	agent, e = r.Update(ctx, agent.ID, personalagentsrepo.PersonalAgentPatch{CWD: str("relative")})
	if e != nil {
		t.Fatal(e)
	}
	spec := json.RawMessage(`{"cadence":"interval","every_min":60}`)
	one, e := r.CreateSchedule(ctx, personalagentsrepo.NewAgentSchedule{AgentID: agent.ID, Schedule: spec, Timezone: "UTC", Directive: "one", Enabled: true})
	if e != nil {
		t.Fatal(e)
	}
	two, e := r.CreateSchedule(ctx, personalagentsrepo.NewAgentSchedule{AgentID: agent.ID, Schedule: spec, Timezone: "UTC", Directive: "two", Enabled: true})
	if e != nil {
		t.Fatal(e)
	}
	run, e := s.Spawn(ctx, agent, &one, "schedule")
	if e != nil {
		t.Fatal(e)
	}
	waitRun(t, r, run.ID)
	if e = s.Close(ctx); e != nil {
		t.Fatal(e)
	}
	one, e = r.GetSchedule(ctx, one.ID)
	if e != nil || one.LastRunAt == nil || one.NextRunAt == nil {
		t.Fatal(one, e)
	}
	two, e = r.GetSchedule(ctx, two.ID)
	if e != nil || two.LastRunAt != nil {
		t.Fatal("sibling cursor changed", two, e)
	}
}
func TestEngineCapturedSnapshotsDoNotAliasMutableCallerValues(t *testing.T) {
	owner := "owner"
	last := "then"
	a := personalagentsrepo.PersonalAgent{Delivery: json.RawMessage(`{"type":"none"}`), CreatedBy: &owner, ChatSessionID: &last}
	got := cloneAgent(a)
	a.Delivery[0] = '!'
	owner = "other"
	last = "later"
	if string(got.Delivery) != `{"type":"none"}` || *got.CreatedBy != "owner" || *got.ChatSessionID != "then" {
		t.Fatal(got)
	}
	last = "initial"
	sc := personalagentsrepo.PersonalAgentSchedule{Schedule: json.RawMessage(`{"cadence":"daily"}`), LastRunAt: &last}
	copy := cloneSchedule(sc)
	sc.Schedule[0] = '!'
	last = "changed"
	if string(copy.Schedule) != `{"cadence":"daily"}` || *copy.LastRunAt != "initial" {
		t.Fatal(copy)
	}
}

// Clear inherited provider credentials and shell/profile redirects in the
// private runner's child environment. Values are never logged.
func privateEngineChildEnv(home string) [][2]string {
	out := make([][2]string, 0, len(os.Environ())+5)
	for _, item := range os.Environ() {
		if key, _, ok := strings.Cut(item, "="); ok {
			out = append(out, [2]string{key, ""})
		}
	}
	return append(out, [2]string{"PATH", ""}, [2]string{"HOME", home}, [2]string{"USERPROFILE", home}, [2]string{"ZDOTDIR", home}, [2]string{"TMPDIR", home})
}
