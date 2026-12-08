package agentrun

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/sessionmanager"
	"otto/internal/workspaces"
)

func TestOwnedChatTurnJoinsPreSpawnOnCancelAndDeadline(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		t.Run(fmt.Sprint(deadline), func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			hook := sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
				close(entered)
				<-release
				panic("private startup stops before PTY")
			})
			f := newManagedFixture(t, hook)
			if deadline {
				f.service.absoluteTimeout = 30 * time.Millisecond
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := f.service.RunOwnedChatTurn(ctx, f.ws, f.user, f.request("owned DB chat startup"))
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("startup did not enter")
			}
			if !deadline {
				cancel()
			}
			select {
			case err := <-done:
				t.Fatalf("startup not joined: %v", err)
			case <-time.After(80 * time.Millisecond):
			}
			unblock()
			select {
			case err := <-done:
				want := "agent turn stopped"
				if deadline {
					want = "absolute deadline exceeded"
				}
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("original startup not joined after release")
			}
			if f.manager.LiveCount() != 0 {
				t.Fatal("private no-process fixture spawned")
			}
		})
	}
}
