package usage

import (
	"context"
	"os"
	"otto/internal/usage/managedartifact"
	"path/filepath"
	"testing"
	"testing/synctest"
)

func TestPrepareManagedClickHousePreservesConfigBinaryAndAnalyticsProfile(t *testing.T) {
	engine := actionEngineFixture(t)
	old := "/old/selected/binary"
	engine.config.ClickHousePath = &old
	analytics := filepath.Join(engine.dir, "clickhouse")
	if e := os.Mkdir(analytics, 0700); e != nil {
		t.Fatal(e)
	}
	canary := filepath.Join(analytics, "history-canary")
	if e := os.WriteFile(canary, []byte("old analytics data"), 0600); e != nil {
		t.Fatal(e)
	}
	called := 0
	candidate, e := engine.prepareManagedClickHouse(context.Background(), func(ctx context.Context, root string) (managedartifact.Candidate, error) {
		called++
		if root != filepath.Join(engine.dir, "managed-artifacts") {
			t.Fatal(root)
		}
		return managedartifact.Candidate{Path: filepath.Join(root, "versioned-candidate")}, nil
	})
	if e != nil || called != 1 || candidate.Path == old || engine.Config().ClickHousePath == nil || *engine.Config().ClickHousePath != old || engine.Available() {
		t.Fatal(candidate, e)
	}
	if raw, e := os.ReadFile(canary); e != nil || string(raw) != "old analytics data" {
		t.Fatal("existing profile changed", e)
	}
	engine.cancel()
}
func TestPrepareManagedClickHouseRejectsSymlinkRootAndClosedAction(t *testing.T) {
	engine := actionEngineFixture(t)
	outside := t.TempDir()
	if e := os.Symlink(outside, filepath.Join(engine.dir, "managed-artifacts")); e != nil {
		t.Fatal(e)
	}
	called := 0
	prepare := func(context.Context, string) (managedartifact.Candidate, error) {
		called++
		return managedartifact.Candidate{}, nil
	}
	if _, e := engine.prepareManagedClickHouse(context.Background(), prepare); e == nil || called != 0 {
		t.Fatal("symlink root used", e)
	}
	engine.actions.closed = true
	if _, e := engine.prepareManagedClickHouse(context.Background(), prepare); e == nil || called != 0 {
		t.Fatal("closed action admitted", e)
	}
	engine.cancel()
}

func TestPrepareManagedClickHouseCloseRetainsOriginalDownloadActionUntilJoin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		engine := actionEngineFixture(t)
		entered := make(chan context.Context, 1)
		release := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			_, e := engine.prepareManagedClickHouse(context.Background(), func(ctx context.Context, root string) (managedartifact.Candidate, error) {
				entered <- ctx
				<-ctx.Done()
				<-release
				return managedartifact.Candidate{}, ctx.Err()
			})
			done <- e
		}()
		run := <-entered
		closed := make(chan struct{})
		go func() { _ = engine.Close(); close(closed) }()
		<-run.Done()
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("engine close discarded active download owner")
		default:
		}
		close(release)
		<-done
		<-closed
	})
}
