package agentrun

import (
	"context"
	"otto/internal/sessionmanager"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Workflow callbacks borrow live run state. A deadline cannot release that state
// until the real startup worker has stopped using it, even if startup ignores ctx.
func TestOwnedSessionTurnJoinsBlockedStartup(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		t.Run(map[bool]string{false: "deadline", true: "canceled"}[canceled], func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			hook := sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
				close(entered)
				<-release
				return sessionmanager.Injection{}, nil
			})
			f := newManagedFixture(t, hook)
			// Register after fixture cleanup so failures release startup before joining.
			t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
			f.service.absoluteTimeout = 40 * time.Millisecond
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := f.request("blocked owned startup")
			var callbacks atomic.Int32
			req.OnReady = func(string) { callbacks.Add(1) }
			done := make(chan error, 1)
			go func() {
				_, e := f.service.RunOwnedSessionTurnWith(ctx, f.ws, f.user, req, TurnOptions{
					Oracle:      true,
					KillOnStall: true,
					OnPhase:     func(Phase) { callbacks.Add(1) },
					OnComplete:  func(CompleteVia) { callbacks.Add(1) },
				})
				done <- e
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("private startup not entered")
			}
			if canceled {
				cancel()
			}
			select {
			case e := <-done:
				t.Fatalf("owned call returned before startup joined: %v", e)
			case <-time.After(100 * time.Millisecond):
			}
			releaseOnce.Do(func() { close(release) })
			select {
			case e := <-done:
				if e == nil {
					t.Fatal("expired turn succeeded")
				}
				if !canceled && !strings.Contains(e.Error(), "absolute deadline exceeded") {
					t.Fatal(e)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("owned startup did not join after release")
			}
			if callbacks.Load() != 0 {
				t.Fatal("expired startup invoked callback", callbacks.Load())
			}
			if f.manager.LiveCount() != 0 {
				t.Fatal("expired startup escaped ownership")
			}
		})
	}
}
