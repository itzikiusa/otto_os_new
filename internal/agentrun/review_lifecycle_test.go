package agentrun

import (
	"context"
	"errors"
	"os"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The private real startup deliberately ignores ctx until the fixture releases it.
// An absolute deadline must return independently; explicit Stop still drains it.
func TestReviewAbsoluteDeadlineIncludesUncooperativeStartup(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		t.Run(map[bool]string{false: "created", true: "resumed"}[resumed], func(t *testing.T) {
			var block atomic.Bool
			entered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			defer releaseOnce.Do(func() { close(release) })
			hook := sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
				if block.Load() {
					close(entered)
					<-release
				}
				return sessionmanager.Injection{}, nil
			})
			f := newManagedFixture(t, hook)
			req := f.request("deadline startup")
			if resumed {
				first, e := f.service.RunSessionTurn(context.Background(), f.ws, f.user, f.request("first"))
				if e != nil {
					t.Fatal(e)
				}
				if e := f.manager.Suspend(context.Background(), first.SessionID); e != nil {
					t.Fatal(e)
				}
				req.ExistingSessionID = &first.SessionID
			}
			block.Store(true)
			f.service.absoluteTimeout = 40 * time.Millisecond
			var ready atomic.Int32
			req.OnReady = func(string) { ready.Add(1) }
			done := make(chan error, 1)
			go func() { _, e := f.service.RunSessionTurn(context.Background(), f.ws, f.user, req); done <- e }()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("private startup not entered")
			}
			var result error
			bounded := false
			select {
			case result = <-done:
				bounded = true
			case <-time.After(250 * time.Millisecond):
			}
			releaseOnce.Do(func() { close(release) })
			if !bounded {
				select {
				case result = <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("released startup never settled")
				}
			}
			if !bounded {
				t.Fatalf("absolute deadline waited for uncooperative startup: %v", result)
			}
			if result == nil || !strings.Contains(result.Error(), "absolute deadline exceeded") {
				t.Fatal(result)
			}
			// Wait for the actual private startup/late cleanup, not merely the returned deadline.
			settled := make(chan struct{})
			go func() { f.service.turns.Wait(); close(settled) }()
			select {
			case <-settled:
			case <-time.After(3 * time.Second):
				t.Fatal("late startup ownership cleanup not joined")
			}
			if ready.Load() != 0 {
				t.Fatal("late startup invoked expired OnReady", ready.Load())
			}
			// The source absolute-timeout resume guard is retire:false and
			// cancelled:false: release the thread alive, do not suspend/retire it.
			if !resumed && f.manager.LiveCount() != 0 {
				t.Fatal("late created startup escaped cleanup", f.manager.LiveCount())
			}
			if resumed {
				if !f.manager.IsLive(*req.ExistingSessionID) {
					t.Fatal("absolute timeout must leave resumed thread live")
				}
				assertManagedTurnReleased(t, f.manager, *req.ExistingSessionID)
				row, e := f.manager.Get(context.Background(), *req.ExistingSessionID)
				if e != nil || row.Status == sessionmodel.Exited {
					t.Fatal("absolute timeout retired resumed thread", row.Status, e)
				}
			}
		})
	}
}

type killReleasedAssistRunner struct {
	doc                     *sourceAssistDoc
	ready, killed, finished chan struct{}
	once                    sync.Once
	killCount               atomic.Int32
	killSID                 string
	mu                      sync.Mutex
}

func (r *killReleasedAssistRunner) RunAgentTurn(ctx context.Context, turn AgentTurn) (TurnResult, error) {
	turn.Request.OnReady("owned-blocked-session")
	if e := os.WriteFile(r.doc.path, []byte("owned preview"), 0600); e != nil {
		return TurnResult{}, e
	}
	<-r.doc.previews
	close(r.ready)
	// The source Script::Hang is not made artificially cooperative with ctx.Done.
	<-r.killed
	close(r.finished)
	return TurnResult{}, errors.New("owned process killed")
}
func (r *killReleasedAssistRunner) KillSession(_ context.Context, id string) error {
	r.mu.Lock()
	r.killSID = id
	r.mu.Unlock()
	r.killCount.Add(1)
	r.once.Do(func() { close(r.killed) })
	return nil
}
func TestReviewAssistKillPrecedesJoiningBlockedTurn(t *testing.T) {
	for _, ownerCancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "deadline", true: "owner-cancel"}[ownerCancel], func(t *testing.T) {
			d, _ := newSourceAssist(t)
			if !ownerCancel {
				cap := 40 * time.Millisecond
				d.cap = &cap
			}
			r := &killReleasedAssistRunner{doc: d, ready: make(chan struct{}), killed: make(chan struct{}), finished: make(chan struct{})}
			var slots AssistSlots
			claim := slots.Claim("doc")
			defer claim.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan AssistOutcome[string], 1)
			go func() { done <- RunAssistJob(ctx, r, d, claim) }()
			select {
			case <-r.ready:
			case <-time.After(time.Second):
				t.Fatal("preview/owned turn not reached")
			}
			if ownerCancel {
				cancel()
			}
			var out AssistOutcome[string]
			bounded := false
			select {
			case out = <-done:
				bounded = true
			case <-time.After(250 * time.Millisecond):
			}
			if !bounded {
				r.once.Do(func() { close(r.killed) })
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("fixture cleanup did not settle")
				}
				t.Fatal("assist joined blocked turn before killing its session")
			}
			r.mu.Lock()
			sid := r.killSID
			r.mu.Unlock()
			if r.killCount.Load() != 1 || sid != "owned-blocked-session" {
				t.Fatal("exact owned kill missing", r.killCount.Load(), sid)
			}
			select {
			case <-r.finished:
			default:
				t.Fatal("assist returned before producer joined")
			}
			if d.parsed.Load() != 0 || d.applied.Load() != 0 {
				t.Fatal("aborted turn parsed/applied")
			}
			if ownerCancel && out.Kind != AssistStopped {
				t.Fatal(out)
			}
			if !ownerCancel && (out.Kind != AssistFailed || out.Stage != AssistDeadline) {
				t.Fatal(out)
			}
			assertAssistPollStopped(t, d)
		})
	}
}

func TestReviewServiceCloseFencesAndJoinsLateStartup(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		t.Run(map[bool]string{false: "created", true: "resumed"}[resumed], func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			defer once.Do(func() { close(release) })
			var block atomic.Bool
			hook := sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
				if block.Load() {
					close(entered)
					<-release
				}
				return sessionmanager.Injection{}, nil
			})
			f := newManagedFixture(t, hook)
			req := f.request("late startup")
			if resumed {
				first, e := f.service.RunSessionTurn(context.Background(), f.ws, f.user, f.request("initial"))
				if e != nil {
					t.Fatal(e)
				}
				if e := f.manager.Suspend(context.Background(), first.SessionID); e != nil {
					t.Fatal(e)
				}
				req.ExistingSessionID = &first.SessionID
			}
			f.service.absoluteTimeout = 40 * time.Millisecond
			block.Store(true)
			var ready atomic.Int32
			req.OnReady = func(string) { ready.Add(1) }
			done := make(chan error, 1)
			go func() { _, e := f.service.RunSessionTurn(context.Background(), f.ws, f.user, req); done <- e }()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("held startup absent")
			}
			select {
			case e := <-done:
				if e == nil || !strings.Contains(e.Error(), "absolute deadline") {
					t.Fatal(e)
				}
			case <-time.After(time.Second):
				t.Fatal("deadline blocked behind startup")
			}
			short, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
			e := f.service.Close(short)
			stop()
			if !errors.Is(e, context.DeadlineExceeded) {
				t.Fatal("Close claimed join while startup held", e)
			}
			if _, e := f.service.RunSessionTurnWith(context.Background(), f.ws, f.user, f.request("forbidden new turn"), TurnOptions{}); e == nil || !strings.Contains(e.Error(), "closed") {
				t.Fatal("closed service admitted turn", e)
			}
			closed := make(chan error, 1)
			go func() { closed <- f.service.Close(context.Background()) }()
			select {
			case e := <-closed:
				t.Fatalf("Close returned before late ownership cleanup: %v", e)
			case <-time.After(20 * time.Millisecond):
			}
			once.Do(func() { close(release) })
			select {
			case e := <-closed:
				if e != nil {
					t.Fatal(e)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("Close did not join released startup")
			}
			if ready.Load() != 0 {
				t.Fatal("late expired callback", ready.Load())
			}
			if !resumed && f.manager.LiveCount() != 0 {
				t.Fatal("late created process not retired")
			}
			if resumed {
				if !f.manager.IsLive(*req.ExistingSessionID) {
					t.Fatal("joined absolute timeout must leave resumed thread live")
				}
				row, e := f.manager.Get(context.Background(), *req.ExistingSessionID)
				if e != nil || row.Status == sessionmodel.Exited {
					t.Fatal("Close retired source resumed thread", row.Status, e)
				}
				assertManagedTurnReleased(t, f.manager, *req.ExistingSessionID)
			}
			if e := f.service.Close(context.Background()); e != nil {
				t.Fatal("subsequent close failed", e)
			}
		})
	}
}

type managedAssistTarget struct {
	*sourceAssistDoc
	turn AgentTurn
}

func (d *managedAssistTarget) Turn(string) AgentTurn { return d.turn }
func TestReviewResumedAssistAbandonmentAndCapHaveDifferentOwnership(t *testing.T) {
	for _, capTurn := range []bool{false, true} {
		t.Run(map[bool]string{false: "abandoned", true: "capped"}[capTurn], func(t *testing.T) {
			f := newManagedFixture(t, nil)
			first, e := f.service.RunSessionTurn(context.Background(), f.ws, f.user, f.request("first"))
			if e != nil {
				t.Fatal(e)
			}
			doc, _ := newSourceAssist(t)
			if capTurn {
				cap := 150 * time.Millisecond
				doc.cap = &cap
			}
			ready := make(chan struct{})
			req := f.request("HANG")
			req.ExistingSessionID = &first.SessionID
			req.OnReady = func(string) { close(ready) }
			target := &managedAssistTarget{sourceAssistDoc: doc, turn: AgentTurn{Workspace: f.ws, User: f.user, Request: req}}
			var slots AssistSlots
			claim := slots.Claim("doc")
			defer claim.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan AssistOutcome[string], 1)
			go func() { done <- RunAssistJob(ctx, f.service, target, claim) }()
			select {
			case <-ready:
			case <-time.After(time.Second):
				t.Fatal("real resumed assist not ready")
			}
			srcWrite(t, doc.path, "active private preview")
			select {
			case <-doc.previews:
			case <-time.After(time.Second):
				t.Fatal("actual resumed preview absent")
			}
			if !capTurn {
				cancel()
			}
			var out AssistOutcome[string]
			select {
			case out = <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("resumed assist did not settle")
			}
			if out.SessionID == nil || *out.SessionID != first.SessionID || doc.parsed.Load() != 0 || doc.applied.Load() != 0 {
				t.Fatal(out)
			}
			closeCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			if e := f.service.Close(closeCtx); e != nil {
				t.Fatal(e)
			}
			row, e := f.manager.Get(context.Background(), first.SessionID)
			if e != nil {
				t.Fatal(e)
			}
			if capTurn {
				if out.Kind != AssistFailed || out.Stage != AssistDeadline || f.manager.IsLive(first.SessionID) || row.Status != sessionmodel.Exited {
					t.Fatal("cap must explicitly retire borrowed session", out, row.Status)
				}
			} else {
				if out.Kind != AssistStopped || !f.manager.IsLive(first.SessionID) || row.Status == sessionmodel.Exited {
					t.Fatal("abandoned future must leave borrowed thread live", out, row.Status)
				}
			}
			assertManagedTurnReleased(t, f.manager, first.SessionID)
			assertAssistPollStopped(t, doc)
		})
	}
}
func TestReviewAssistCapBeforeReadyOwnsLateStartupCleanup(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		t.Run(map[bool]string{false: "created", true: "resumed"}[resumed], func(t *testing.T) {
			var block atomic.Bool
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			defer once.Do(func() { close(release) })
			hook := sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
				if block.Load() {
					close(entered)
					<-release
				}
				return sessionmanager.Injection{}, nil
			})
			f := newManagedFixture(t, hook)
			req := f.request("held assist")
			if resumed {
				first, e := f.service.RunSessionTurn(context.Background(), f.ws, f.user, f.request("first"))
				if e != nil {
					t.Fatal(e)
				}
				if e := f.manager.Suspend(context.Background(), first.SessionID); e != nil {
					t.Fatal(e)
				}
				req.ExistingSessionID = &first.SessionID
			}
			block.Store(true)
			var ready atomic.Int32
			req.OnReady = func(string) { ready.Add(1) }
			doc, _ := newSourceAssist(t)
			cap := 40 * time.Millisecond
			doc.cap = &cap
			target := &managedAssistTarget{sourceAssistDoc: doc, turn: AgentTurn{Workspace: f.ws, User: f.user, Request: req}}
			var slots AssistSlots
			claim := slots.Claim("doc")
			defer claim.Close()
			done := make(chan AssistOutcome[string], 1)
			go func() { done <- RunAssistJob(context.Background(), f.service, target, claim) }()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("held assist startup absent")
			}
			var out AssistOutcome[string]
			bounded := false
			select {
			case out = <-done:
				bounded = true
			case <-time.After(250 * time.Millisecond):
			}
			if !bounded {
				once.Do(func() { close(release) })
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("late test cleanup stuck")
				}
				t.Fatal("assist cap waited for startup before OnReady")
			}
			if out.Kind != AssistFailed || out.Stage != AssistDeadline || out.SessionID != nil {
				t.Fatal(out)
			}
			short, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
			e := f.service.Close(short)
			stop()
			if !errors.Is(e, context.DeadlineExceeded) {
				t.Fatal("late startup was not owned", e)
			}
			once.Do(func() { close(release) })
			closeCtx, stopClose := context.WithTimeout(context.Background(), 3*time.Second)
			defer stopClose()
			if e := f.service.Close(closeCtx); e != nil {
				t.Fatal(e)
			}
			if ready.Load() != 0 || doc.parsed.Load() != 0 || doc.applied.Load() != 0 {
				t.Fatal("late assist escaped fence", ready.Load())
			}
			if resumed {
				if !f.manager.IsLive(*req.ExistingSessionID) {
					t.Fatal("unpublished borrowed startup must remain live")
				}
				assertManagedTurnReleased(t, f.manager, *req.ExistingSessionID)
			} else if f.manager.LiveCount() != 0 {
				t.Fatal("late created startup survived cap")
			}
			assertAssistPollStopped(t, doc)
		})
	}
}
