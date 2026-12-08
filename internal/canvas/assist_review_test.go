package canvas

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"otto/internal/agentrun"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/workspaces"
)

func TestAssistReviewCanceledStartupCannotRecreateRemovedPreview(t *testing.T) {
	f, _, o := canvasAssistFixture(t)
	home := t.TempDir()
	entered := make(chan string, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	hook := sessionmanager.PreSpawnHookFunc(func(_ context.Context, _ workspaces.Workspace, cwd, _ string, _ *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		entered <- cwd
		<-release
		if err := os.MkdirAll(cwd, 0700); err != nil {
			panic(err)
		}
		if err := os.WriteFile(filepath.Join(cwd, "late-private-context"), []byte("owned fixture"), 0600); err != nil {
			panic(err)
		}
		// Hook errors are source best-effort, so returning an error would still
		// reach openpty. This explicit synthetic panic is captured by the real
		// shared runner and GUARANTEES no PTY/native/helper/provider execution.
		panic("private review startup failure before PTY")
	})
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"review-noexec": {Cmd: filepath.Join(home, "never-execute")}}, meta.Host{LookupEnv: func(k string) (string, bool) { return home, k == "HOME" }, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(f.store), f.bus, registry, sessionmanager.Options{Home: home, DataDir: o.DataDir, Isolated: true, PreSpawnHook: hook})
	runs := agentrun.NewService(manager)
	providers, err := providerresolve.New(f.store, registry)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.New(f.store).Put(context.Background(), settings.DefaultProviderKey, json.RawMessage(`"review-noexec"`)); err != nil {
		t.Fatal(err)
	}
	o.Manager, o.Runs, o.Providers = manager, runs, providers
	s, err := NewAssist(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		unblock()
		s.Close()
		if err := runs.Close(context.Background()); err != nil {
			t.Error(err)
		}
		if _, err := manager.ShutdownAll(context.Background()); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	returned := make(chan error, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				returned <- fmt.Errorf("unexpected caller panic: %v", p)
			}
		}()
		_, err := s.Preview(ctx, f.users["editor"], AssistReq{Prompt: "private", WorkspaceID: ptr("w1")})
		returned <- err
	}()
	var cwd string
	select {
	case cwd = <-entered:
	case err := <-returned:
		t.Fatal("preview failed before private hook", err)
	case <-time.After(3 * time.Second):
		t.Fatal("private startup never reached hook")
	}
	cancel()
	// The current source-shaped abandon path returns while startup is owned
	// elsewhere. A corrected joined path may wait: release after the bounded
	// observation window, without treating that delay as a performance failure.
	early := false
	select {
	case <-returned:
		early = true
	case <-time.After(time.Second):
	}
	unblock()
	if !early {
		select {
		case <-returned:
		case <-time.After(3 * time.Second):
			t.Fatal("released private startup did not settle")
		}
	}
	s.Close()
	if err := runs.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cwd); !os.IsNotExist(err) {
		t.Fatalf("joined canceled preview left recreated scratch %s: %v (returned before startup release=%v)", cwd, err, early)
	}
	if manager.LiveCount() != 0 {
		t.Fatal("fixture unexpectedly owns live process")
	}
}
