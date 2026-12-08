package agentrun

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type managedFixture struct {
	manager  *sessionmanager.Manager
	service  *Service
	ws       workspaces.Workspace
	user     identity.User
	home     string
	registry *meta.Registry
}

func newManagedFixture(t *testing.T, hook sessionmanager.PreSpawnHook, modify ...func(*sessionmanager.Options, *state.Store)) *managedFixture {
	t.Helper()
	home := t.TempDir()
	work := t.TempDir()
	data := t.TempDir()
	ctx := context.Background()
	store, e := featureTemplate.Clone(ctx, data)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	e = store.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, e := tx.Exec("INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('owner','owner','x','Owner',0,'2026-01-01T00:00:00+00:00'),('other','other','x','Other',0,'2026-01-01T00:00:00+00:00')"); e != nil {
			return e
		}
		_, e := tx.Exec("INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Fixture',?,'2026-01-01T00:00:00+00:00')", work)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(128)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	script := filepath.Join(t.TempDir(), "private-agent")
	// This real private PTY executable implements the final artifact protocol.
	// It never launches or delegates to an installed/commercial agent.
	body := `#!/bin/sh
printf 'fixture ready\n'
count=0
hang=0
while IFS= read -r line; do
 case "$line" in *HANG*) hang=1 ;; esac
 case "$line" in
 *'OTTO FINAL REPLY:'*)
  if [ "$hang" = 1 ]; then continue; fi
  path=$(printf '%s' "$line" | sed 's/.*atomically rename it to \([^ ]*\) as your FINAL.*/\1/')
  count=$((count+1))
  printf '{"reply":' > "$path"
  printf 'working\n'
  sleep 0.05
  printf '{"reply":"reply-%s"}' "$count" > "$path.tmp"
  mv "$path.tmp" "$path"
  printf 'published\n'
 ;;
 esac
done
`
	if e := os.WriteFile(script, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: script, Args: []string{"fresh", "{sid}"}, ResumeArgs: []string{"resume", "{sid}"}}}, meta.Host{LookupEnv: func(key string) (string, bool) {
		if key == "HOME" {
			return home, true
		}
		if key == "PATH" {
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	options := sessionmanager.Options{Home: home, DataDir: data, PreSpawnHook: hook}
	for _, apply := range modify {
		apply(&options, store)
	}
	manager := sessionmanager.New(sessionsrepo.New(store), bus, registry, options)
	service := NewService(manager)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if e := service.Close(ctx); e != nil {
			t.Error("turn service cleanup not joined", e)
			return
		}
		if _, _, e := manager.ShutdownForRestart(ctx); e != nil {
			t.Error(e)
		}
	})
	return &managedFixture{manager: manager, service: service, ws: workspaces.Workspace{ID: "ws", RootPath: work}, user: identity.User{ID: "owner"}, home: home, registry: registry}
}
func (f *managedFixture) request(prompt string) TurnRequest {
	return TurnRequest{Title: "private managed agent", CWD: f.ws.RootPath, Provider: "fixture", Meta: json.RawMessage(`{}`), Prompt: prompt, StuckAfter: 30 * time.Second}
}
func TestManagedPrivatePTYResultAndResumeSameSession(t *testing.T) {
	t.Parallel()
	f := newManagedFixture(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req := f.request("first real turn")
	ready := ""
	req.OnReady = func(id string) { ready = id }
	first, e := f.service.RunSessionTurn(ctx, f.ws, f.user, req)
	if e != nil {
		t.Fatal(e)
	}
	if first.Reply != "reply-1" || first.SessionID == "" || first.SessionID != ready {
		t.Fatalf("%+v ready=%s", first, ready)
	}
	req = f.request("second real turn")
	req.ExistingSessionID = &first.SessionID
	second, e := f.service.RunSessionTurn(ctx, f.ws, f.user, req)
	if e != nil {
		t.Fatal(e)
	}
	if second.SessionID != first.SessionID || second.Reply != "reply-2" {
		t.Fatalf("%+v vs %+v", first, second)
	}
	if !f.manager.IsLive(first.SessionID) || f.manager.EngineTurnOpen(first.SessionID) {
		t.Fatal("successful session/hold lifecycle")
	}
}
func TestManagedCancellationKillsCreatedAndSuspendsResumed(t *testing.T) {
	t.Parallel()
	f := newManagedFixture(t, nil)
	for _, resumed := range []bool{false, true} {
		t.Run(map[bool]string{false: "created", true: "resumed"}[resumed], func(t *testing.T) {
			var existing *string
			if resumed {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				r, e := f.service.RunSessionTurn(ctx, f.ws, f.user, f.request("create thread"))
				if e != nil {
					t.Fatal(e)
				}
				existing = &r.SessionID
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := f.request("HANG")
			req.ExistingSessionID = existing
			var sid string
			req.OnReady = func(id string) { sid = id; cancel() }
			_, e := f.service.RunSessionTurn(ctx, f.ws, f.user, req)
			if e == nil {
				t.Fatal("canceled succeeded")
			}
			if sid == "" || f.manager.IsLive(sid) || f.manager.EngineTurnOpen(sid) {
				t.Fatalf("unjoined cleanup %s %v", sid, e)
			}
			assertManagedTurnReleased(t, f.manager, sid)
			row, e := f.manager.Get(context.Background(), sid)
			if e != nil {
				t.Fatal(e)
			}
			want := sessionmodel.Exited
			if resumed {
				want = sessionmodel.Reconnectable
			}
			if row.Status != want {
				t.Fatalf("%s != %s", row.Status, want)
			}
		})
	}
}
func TestManagedResumeAuthorityUsesPersistedOwner(t *testing.T) {
	t.Parallel()
	f := newManagedFixture(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, e := f.service.RunSessionTurn(ctx, f.ws, f.user, f.request("first"))
	if e != nil {
		t.Fatal(e)
	}
	req := f.request("foreign")
	req.ExistingSessionID = &r.SessionID
	for _, live := range []bool{true, false} {
		if !live {
			if e := f.manager.Suspend(ctx, r.SessionID); e != nil {
				t.Fatal(e)
			}
		}
		if e := f.service.RequireOwnedResume(ctx, f.ws.ID, f.user.ID, &r.SessionID); e != nil {
			t.Fatal("owner cannot resume", live, e)
		}
		for _, c := range []struct {
			ws   workspaces.Workspace
			user identity.User
		}{{f.ws, identity.User{ID: "other"}}, {workspaces.Workspace{ID: "elsewhere", RootPath: f.ws.RootPath}, f.user}} {
			_, e := f.service.RunSessionTurn(ctx, c.ws, c.user, req)
			var domain core.Error
			if !errors.As(e, &domain) || domain.Kind != core.Forbidden {
				t.Fatal(live, e)
			}
		}
		if live && !f.manager.IsLive(r.SessionID) {
			t.Fatal("foreign caller stopped owned session")
		}
	}

}
func TestManagedCanceledStartupJoinsBeforeReturn(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	hook := sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		close(entered)
		<-release
		return sessionmanager.Injection{}, nil
	})
	f := newManagedFixture(t, hook)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, e := f.service.RunSessionTurn(ctx, f.ws, f.user, f.request("cancel startup")); done <- e }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("startup not entered")
	}
	cancel()
	select {
	case e := <-done:
		t.Fatalf("returned before joined startup: %v", e)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case e := <-done:
		if e == nil || !strings.Contains(e.Error(), "stopped") {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("startup cancellation not drained")
	}
	turnLeases.Lock()
	held := len(turnLeases.entries)
	turnLeases.Unlock()
	if held != 0 {
		t.Fatal("startup ownership reservation retained", held)
	}
	if f.manager.LiveCount() != 0 {
		t.Fatal("late-created process leaked")
	}
}

func TestManagedCanceledQueuedResumeNeverStopsPredecessor(t *testing.T) {
	t.Parallel()
	f := newManagedFixture(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first, e := f.service.RunSessionTurn(ctx, f.ws, f.user, f.request("first"))
	if e != nil {
		t.Fatal(e)
	}
	release, e := acquireSessionLease(ctx, first.SessionID)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	queued, cancelQueued := context.WithCancel(context.Background())
	req := f.request("must never submit")
	req.ExistingSessionID = &first.SessionID
	req.OnReady = func(string) { t.Error("canceled waiter admitted") }
	done := make(chan error, 1)
	go func() { _, e := f.service.RunSessionTurn(queued, f.ws, f.user, req); done <- e }()
	select {
	case e := <-done:
		t.Fatalf("queued resume completed before cancellation: %v", e)
	case <-time.After(20 * time.Millisecond):
	}
	cancelQueued()
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("queued cancel succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("canceled waiter blocked")
	}
	if !f.manager.IsLive(first.SessionID) {
		t.Fatal("waiter stopped predecessor")
	}
	blocked, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if r, e := acquireSessionLease(blocked, first.SessionID); e == nil {
		r()
		t.Fatal("waiter released predecessor reservation")
	}
	release()
	req = f.request("real successor")
	req.ExistingSessionID = &first.SessionID
	second, e := f.service.RunSessionTurn(ctx, f.ws, f.user, req)
	if e != nil || second.SessionID != first.SessionID || second.Reply != "reply-2" {
		t.Fatal(second, e)
	}
}
func TestManagedFailedResumedTurnStaysOpenCreatedTurnRetires(t *testing.T) {
	t.Parallel()
	f := newManagedFixture(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	first, e := f.service.RunSessionTurn(ctx, f.ws, f.user, f.request("create thread"))
	if e != nil {
		t.Fatal(e)
	}
	req := f.request("HANG")
	req.StuckAfter = 0
	req.ExistingSessionID = &first.SessionID
	_, e = f.service.RunSessionTurnWith(ctx, f.ws, f.user, req, TurnOptions{KillOnStall: true, Oracle: true})
	if e == nil || !strings.Contains(e.Error(), "looks stuck") {
		t.Fatal(e)
	}
	if !f.manager.IsLive(first.SessionID) {
		t.Fatal("failed turn killed resumed thread")
	}
	leaseCtx, stopLease := context.WithTimeout(ctx, time.Second)
	lease, e := acquireSessionLease(leaseCtx, first.SessionID)
	stopLease()
	if e != nil {
		t.Fatal("failed turn retained admission", e)
	}
	lease()
	req.ExistingSessionID = nil
	created, e := f.service.RunSessionTurnWith(ctx, f.ws, f.user, req, TurnOptions{KillOnStall: true, Oracle: true})
	if e == nil || created.SessionID == "" || f.manager.IsLive(created.SessionID) {
		t.Fatal(created, e)
	}
	createdRow, readErr := f.manager.Get(ctx, created.SessionID)
	if readErr != nil || createdRow.Status != sessionmodel.Exited {
		t.Fatal(createdRow.Status, readErr)
	}
}

func TestManagedOwnerCancellationPrecedesReadyArtifactAcceptance(t *testing.T) {
	t.Parallel()
	f := newManagedFixture(t, nil)
	path := filepath.Join(t.TempDir(), "owned-result.txt")
	if e := os.WriteFile(path, []byte("complete"), 0600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	completed := false
	opts := TurnOptions{DoneFile: &path, DoneFileValidator: func(s string) bool { return s == "complete" }, Oracle: true, KillOnStall: true, OnPhase: func(p Phase) {
		if p.Kind == PhasePromptAccepted {
			cancel()
		}
	}, OnComplete: func(CompleteVia) { completed = true }}
	out, e := f.service.RunSessionTurnWith(ctx, f.ws, f.user, f.request("real prompt"), opts)
	if e == nil || completed || f.manager.IsLive(out.SessionID) {
		t.Fatalf("canceled turn accepted result %+v %v complete=%v", out, e, completed)
	}
}

func TestSourceSessionLeasesHoldThroughCleanupAndPrune(t *testing.T) {
	a, b := core.NewID(), core.NewID()
	release, e := acquireSessionLease(context.Background(), a)
	if e != nil {
		t.Fatal(e)
	}
	otherCtx, otherCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer otherCancel()
	other, e := acquireSessionLease(otherCtx, b)
	if e != nil {
		t.Fatal("independent session blocked", e)
	}
	other()
	finish, cleaned := make(chan struct{}), make(chan struct{})
	go func() { <-finish; release(); close(cleaned) }()
	before, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if next, e := acquireSessionLease(before, a); e == nil {
		next()
		t.Fatal("admitted before cleanup")
	}
	close(finish)
	<-cleaned
	after, stopAfter := context.WithTimeout(context.Background(), time.Second)
	defer stopAfter()
	next, e := acquireSessionLease(after, a)
	if e != nil {
		t.Fatal(e)
	}
	next()
	turnLeases.Lock()
	_, exists := turnLeases.entries[a]
	turnLeases.Unlock()
	if exists {
		t.Fatal("released lease retained registry entry")
	}
}
func TestManagedCanceledResumeStartupJoinsAndLeavesThreadResumable(t *testing.T) {
	t.Parallel()
	var block atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	hook := sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		if block.Load() {
			close(entered)
			<-release
		}
		return sessionmanager.Injection{}, nil
	})
	f := newManagedFixture(t, hook)
	initial, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	first, e := f.service.RunSessionTurn(initial, f.ws, f.user, f.request("create thread"))
	if e != nil {
		t.Fatal(e)
	}
	if e := f.manager.Suspend(context.Background(), first.SessionID); e != nil {
		t.Fatal(e)
	}
	block.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	req := f.request("resume canceled")
	req.ExistingSessionID = &first.SessionID
	go func() { _, e := f.service.RunSessionTurn(ctx, f.ws, f.user, req); done <- e }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("resume startup not entered")
	}
	cancel()
	select {
	case e := <-done:
		t.Fatalf("resume returned before joined startup %v", e)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("canceled resumed startup succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("resume startup not joined")
	}
	assertManagedTurnReleased(t, f.manager, first.SessionID)
	if f.manager.IsLive(first.SessionID) {
		t.Fatal("resumed process left live after stop")
	}
	row, e := f.manager.Get(context.Background(), first.SessionID)
	if e != nil || row.Status != sessionmodel.Reconnectable {
		t.Fatal(row.Status, e)
	}
	lease, e := acquireSessionLease(context.Background(), first.SessionID)
	if e != nil {
		t.Fatal(e)
	}
	lease()
}

func TestSourceAbsentAndMissingResumeAuthorityAndFreshFallback(t *testing.T) {
	f := newManagedFixture(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	missing := core.NewID()
	if e := f.service.RequireOwnedResume(ctx, f.ws.ID, f.user.ID, nil); e != nil {
		t.Fatal(e)
	}
	if e := f.service.RequireOwnedResume(ctx, f.ws.ID, f.user.ID, &missing); e != nil {
		t.Fatal(e)
	}
	req := f.request("fresh fallback")
	req.ExistingSessionID = &missing
	got, e := f.service.RunSessionTurn(ctx, f.ws, f.user, req)
	if e != nil || got.SessionID == "" || got.SessionID == missing || got.Reply != "reply-1" {
		t.Fatal(got, e)
	}
}

func assertManagedTurnReleased(t *testing.T, m *sessionmanager.Manager, id string) {
	t.Helper()
	if m.EngineTurnOpen(id) {
		t.Fatal("turn ownership hold survived return", id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	release, e := acquireSessionLease(ctx, id)
	if e != nil {
		t.Fatal("turn admission survived cleanup", e)
	}
	release()
}
