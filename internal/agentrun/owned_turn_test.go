package agentrun

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/sessionmanager"
	"otto/internal/workspaces"
)

func TestOwnedAgentTurnJoinsPrivateStartupOnCancelAndDeadline(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel", true: "absolute-deadline"}[deadline], func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			defer unblock()
			hook := sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
				close(entered)
				<-release
				// Deliberate captured worker panic guarantees no execution can
				// reach openpty. Ordinary hook errors are source best-effort.
				panic("owned startup fixture stops before PTY")
			})
			f := newManagedFixture(t, hook)
			if deadline {
				f.service.absoluteTimeout = 200 * time.Millisecond
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			returned := make(chan error, 1)
			go func() {
				defer func() {
					if p := recover(); p != nil {
						returned <- fmt.Errorf("unexpected caller panic: %v", p)
					}
				}()
				_, err := f.service.RunOwnedAgentTurn(ctx, AgentTurn{Workspace: f.ws, User: f.user, Request: f.request("owned private startup")})
				returned <- err
			}()
			select {
			case <-entered:
			case err := <-returned:
				t.Fatal("returned before private hook", err)
			case <-time.After(3 * time.Second):
				t.Fatal("startup did not reach private hook")
			}
			if !deadline {
				cancel()
			}
			// Allow the private deadline to fire; bounded observation is not a
			// runtime performance assertion. Startup remains blocked throughout.
			observe := 50 * time.Millisecond
			if deadline {
				observe = 300 * time.Millisecond
			}
			early := false
			var err error
			select {
			case err = <-returned:
				early = true
			case <-time.After(observe):
			}
			unblock()
			if !early {
				select {
				case err = <-returned:
				case <-time.After(3 * time.Second):
					t.Fatal("released startup did not join")
				}
			}
			if early {
				t.Error("owned turn returned while its startup worker was blocked")
			}
			want := "agent turn stopped"
			if deadline {
				want = "absolute deadline exceeded"
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("error=%v, want %q", err, want)
			}
			if f.manager.LiveCount() != 0 {
				t.Fatal("fixture unexpectedly launched a process")
			}
		})
	}
}

func TestOwnedAgentTurnDoesNotJoinUnrelatedStartup(t *testing.T) {
	entered := make(chan string, 2)
	firstRelease, secondRelease := make(chan struct{}), make(chan struct{})
	var firstOnce, secondOnce sync.Once
	unblockFirst := func() { firstOnce.Do(func() { close(firstRelease) }) }
	unblockSecond := func() { secondOnce.Do(func() { close(secondRelease) }) }
	defer unblockFirst()
	defer unblockSecond()
	var firstCWD string
	hook := sessionmanager.PreSpawnHookFunc(func(_ context.Context, _ workspaces.Workspace, cwd, _ string, _ *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		entered <- cwd
		if cwd == firstCWD {
			<-firstRelease
		} else {
			<-secondRelease
		}
		panic("private own-turn isolation fixture stops before PTY")
	})
	f := newManagedFixture(t, hook)
	firstCWD = filepath.Join(f.ws.RootPath, "first")
	secondCWD := filepath.Join(f.ws.RootPath, "second")
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	secondCtx, cancelSecond := context.WithCancel(context.Background())
	defer cancelSecond()
	start := func(ctx context.Context, cwd string) <-chan error {
		out := make(chan error, 1)
		go func() {
			defer func() {
				if p := recover(); p != nil {
					out <- fmt.Errorf("unexpected caller panic: %v", p)
				}
			}()
			req := f.request("private independent turn")
			req.CWD = cwd
			_, err := f.service.RunOwnedAgentTurn(ctx, AgentTurn{Workspace: f.ws, User: f.user, Request: req})
			out <- err
		}()
		return out
	}
	first, second := start(firstCtx, firstCWD), start(secondCtx, secondCWD)
	for range 2 {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("independent startups did not both enter private hooks")
		}
	}
	cancelFirst()
	cancelSecond()
	unblockFirst()
	select {
	case err := <-first:
		if err == nil || !strings.Contains(err.Error(), "agent turn stopped") {
			t.Error("first canceled turn", err)
		}
	case <-time.After(time.Second):
		t.Error("first turn waited for unrelated blocked startup")
	}
	select {
	case err := <-second:
		t.Error("second turn returned before its startup joined", err)
	default:
	}
	unblockSecond()
	select {
	case err := <-second:
		if err == nil || !strings.Contains(err.Error(), "agent turn stopped") {
			t.Error("second canceled turn", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("second released startup did not join")
	}
}
