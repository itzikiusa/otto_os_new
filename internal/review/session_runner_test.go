package review

import (
	"context"
	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
)

type sessionRunnerFixture struct {
	runner   *SessionRunner
	manager  *sessionmanager.Manager
	runs     *agentrun.Service
	reviews  *Repository
	user     identity.User
	ws       workspaces.Workspace
	registry *meta.Registry
}

func newSessionRunnerFixture(t *testing.T, hook sessionmanager.PreSpawnHook, overrides any) *sessionRunnerFixture {
	t.Helper()
	reviews, store := reviewRepo(t)
	ctx := context.Background()
	user, e := identity.New(store).Create(ctx, "owner", "unused-fixture-hash", "Owner", true)
	must(t, e)
	ws, e := workspaces.New(store).Create(ctx, "Private", t.TempDir(), user.ID)
	must(t, e)
	bus, e := events.NewBus(128)
	must(t, e)
	t.Cleanup(bus.Close)
	home := t.TempDir()
	registry := meta.NewRegistry(overrides, meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		if k == "PATH" {
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(store), bus, registry, sessionmanager.Options{Home: home, DataDir: t.TempDir(), PreSpawnHook: hook})
	runs := agentrun.NewService(manager)
	t.Cleanup(func() {
		must(t, runs.Close(context.Background()))
		_, _, e := manager.ShutdownForRestart(context.Background())
		must(t, e)
	})
	runner, e := NewSessionRunner(SessionRunnerOptions{Manager: manager, Runs: runs, Reviews: reviews, Registry: registry, TempDir: t.TempDir()})
	must(t, e)
	return &sessionRunnerFixture{runner: runner, manager: manager, runs: runs, reviews: reviews, user: user, ws: ws, registry: registry}
}
func TestSessionRunnerCanceledAdmissionNeverCreatesProcessOrLeaksState(t *testing.T) {
	f := newSessionRunnerFixture(t, nil, nil)
	v := newReview(t, f.reviews)
	states := NewSharedStates([]AgentState{stateAgent("a", "pending")})
	must(t, f.reviews.SetAgents(context.Background(), v.ID, states.Snapshot()))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := f.runner.Run(ctx, SessionRunRequest{Workspace: f.ws, User: f.user, Provider: "codex", CWD: f.ws.RootPath, ReviewID: v.ID, AgentIndex: 0, States: states, Prompt: "must not launch", TimeoutSeconds: 600})
	if !result.Errored || len(result.Findings) != 0 || f.manager.LiveCount() != 0 {
		t.Fatal(result)
	}
	row, e := f.reviews.GetReview(context.Background(), v.ID)
	must(t, e)
	if row.Agents[0].Status != "error" || row.Agents[0].Note != "stopped by user" || row.Agents[0].SessionID != nil {
		t.Fatal(row.Agents)
	}
}
func TestSharedReviewStatesOwnSnapshots(t *testing.T) {
	a := stateAgent("a", "pending")
	a.SessionID = ptr("s")
	a.LensSlugs = []string{"a"}
	a.Findings = []Finding{{Path: ptr("a.rs"), Body: "body"}}
	s := NewSharedStates([]AgentState{a})
	a.LensSlugs[0] = "mutated"
	*a.SessionID = "mutated"
	a.Findings[0].Body = "mutated"
	snap := s.Snapshot()
	if snap[0].LensSlugs[0] != "a" || *snap[0].SessionID != "s" || snap[0].Findings[0].Body != "body" {
		t.Fatal(snap)
	}
	*snap[0].Findings[0].Path = "changed"
	if *s.Snapshot()[0].Findings[0].Path != "a.rs" {
		t.Fatal("snapshot aliases shared state")
	}
	_ = filepath.Separator
}
