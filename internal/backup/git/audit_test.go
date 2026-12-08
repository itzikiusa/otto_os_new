//go:build !otto_git_plugin_only

package backupgit

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// Exercises the same canonical/locked execution stage as run, without opening a
// repository or starting Git. Root separately runs the real HTTP alias/subdir case.
func TestMutationAuditUsesOwnedContextCanonicalLockAndCloseJoin(t *testing.T) {
	lifetime, stop := context.WithCancel(context.Background())
	defer stop()
	tr := &Transport{ctx: lifetime, cancel: stop}
	repo := &Repository{path: filepath.Join(t.TempDir(), "canonical")}
	request, disconnect := context.WithCancel(context.Background())
	entered, release := make(chan struct{}), make(chan struct{})
	request = WithMutationAudit(request, func(ctx context.Context, action, canonical string, detail any) {
		if action != "state.git.sync" || canonical != repo.path {
			t.Error(action, canonical)
		}
		if detail.(map[string]any)["action"] != "push" {
			t.Error(detail)
		}
		if ctx.Err() != nil {
			t.Error("request disconnect canceled accepted audit", ctx.Err())
		}
		locks.Lock()
		slot := locks.entries[canonical]
		held := slot != nil && slot.references > 0 && len(slot.gate) == 0
		locks.Unlock()
		if !held {
			t.Error("canonical lock released before audit")
		}
		close(entered)
		<-release
	})
	ctx, done, err := tr.begin(request)
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() {
		defer done()
		_, err := runCanonical(tr, ctx, repo, "state.git.sync", map[string]any{"action": "push"}, true, func(ctx context.Context, _ *Repository) (int, error) {
			disconnect()
			if ctx.Err() != nil {
				return 0, errors.New("owned context lost")
			}
			return 1, nil
		})
		finished <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("audit not entered")
	}
	closed := make(chan struct{})
	go func() { tr.Close(); close(closed) }()
	select {
	case <-lifetime.Done():
	case <-time.After(time.Second):
		t.Fatal("Close did not fence owned work")
	}
	select {
	case <-closed:
		t.Fatal("Close returned before audit joined")
	default:
	}
	close(release)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close did not join completed audit")
	}
	locks.Lock()
	_, exists := locks.entries[repo.path]
	locks.Unlock()
	if exists {
		t.Fatal("canonical lock leaked")
	}
}

func TestMutationAuditOnlyAfterSuccessfulMutation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr := &Transport{ctx: ctx, cancel: cancel}
	called := false
	request := WithMutationAudit(ctx, func(context.Context, string, string, any) { called = true })
	repo := &Repository{path: filepath.Join(t.TempDir(), "canonical")}
	failure := errors.New("private failure")
	if _, err := runCanonical(tr, request, repo, "state.git.commit", nil, true, func(context.Context, *Repository) (int, error) { return 0, failure }); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if called {
		t.Fatal("failed mutation audited as success")
	}
	if _, err := runCanonical(tr, request, repo, "", nil, true, func(context.Context, *Repository) (int, error) { return 1, nil }); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("read-only preview emitted mutation audit")
	}
}
