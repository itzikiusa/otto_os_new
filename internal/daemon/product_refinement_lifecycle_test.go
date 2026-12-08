package daemon

import (
	"context"
	"errors"
	"otto/internal/agentrun"
	"otto/internal/meta"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/swarmrepo"
	"otto/internal/workspaces"
	"sync"
	"testing"
	"time"
)

func TestProductRefinementDisconnectedSendAndExactStopRetainActualStartupUntilJoined(t *testing.T) {
	f, o := privateProductHost(t)
	ctx := context.Background()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: "/bin/sh", Args: []string{}}}, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	hook := sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		close(entered)
		<-release
		panic("owned source refinement test prevents PTY allocation")
	})
	manager := sessionmanager.New(sessionsrepo.New(f.store), f.bus, registry, sessionmanager.Options{Home: o.Home, DataDir: t.TempDir(), PreSpawnHook: hook, Isolated: true})
	turns := agentrun.NewService(manager)
	o.Manager, o.Turns, o.Providers = manager, turns, registry
	o.DataDir = t.TempDir()
	o.Swarm = swarmrepo.New(f.store)
	owner, e := composeProduct(ctx, f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		unblock()
		if e := owner.Close(ctx); e != nil {
			t.Error(e)
		}
		if e := turns.Close(ctx); e != nil {
			t.Error(e)
		}
		if _, e := manager.ShutdownAll(ctx); e != nil {
			t.Error(e)
		}
	}()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: f.session.WorkspaceID, SourceKind: "draft", Title: "Owned refinement cancellation", Stage: "draft", TreeKind: "story", CreatedBy: f.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	thread, e := owner.refinement.CreateThread(ctx, f.owner, story.ID, product.CreateRefinementRequest{})
	if e != nil {
		t.Fatal(e)
	}
	caller, cancel := context.WithCancel(ctx)
	defer cancel()
	returned := make(chan error, 1)
	go func() {
		_, e := owner.refinement.SendMessage(caller, f.owner, thread.ID, product.SendRefinementRequest{Body: "owned user text", TurnID: ptrForProduct("exact-source-turn"), Provider: ptrForProduct("fixture")})
		returned <- e
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("actual manager did not reach pre-spawn hook")
	}
	if stopped, e := owner.refinement.StopTurn(ctx, f.owner, thread.ID, "stale"); e != nil || stopped {
		t.Fatal(stopped, e)
	}
	cancel()
	select {
	case e := <-returned:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("disconnected HTTP observer did not return")
	}
	stopped := make(chan bool, 1)
	go func() {
		ok, e := owner.refinement.StopTurn(ctx, f.owner, thread.ID, "exact-source-turn")
		if e != nil {
			t.Error(e)
		}
		stopped <- ok
	}()
	select {
	case <-stopped:
		t.Fatal("Stop relinquished owned startup before join")
	case <-time.After(10 * time.Millisecond):
	}
	if _, e = owner.refinement.SendMessage(ctx, f.owner, thread.ID, product.SendRefinementRequest{Body: "must not be recorded", TurnID: ptrForProduct("new-source-turn")}); e == nil {
		t.Fatal("overlap admitted")
	}
	if _, e = owner.refinement.ArchiveThread(ctx, f.owner, thread.ID); e != nil {
		t.Fatal("source archive unexpectedly waits for turn", e)
	}
	short, finish := context.WithTimeout(ctx, 10*time.Millisecond)
	defer finish()
	if e = owner.Close(short); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("partial Close lost reachable owner", e)
	}
	unblock()
	select {
	case ok := <-stopped:
		if !ok {
			t.Fatal("exact Stop missed accepted worker")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cleanup not joined")
	}
	if e = owner.Close(ctx); e != nil {
		t.Fatal(e)
	}
	detail, e := owner.refinement.GetThread(ctx, f.owner, thread.ID)
	if e != nil || len(detail.Messages) != 1 || detail.Messages[0].Body != "owned user text" || detail.Messages[0].Role != "user" {
		t.Fatal(detail, e)
	}
	versions, e := o.Repository.ListVersions(ctx, story.ID)
	if e != nil || len(versions) != 0 {
		t.Fatal("late result published", versions, e)
	}
	if manager.LiveCount() != 0 {
		t.Fatal("sentinel hook reached actual PTY")
	}
}
