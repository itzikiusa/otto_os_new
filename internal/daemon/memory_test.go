package daemon

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/memory"
	"otto/internal/workspaces"
)

func TestSharedMemoryHostOneActualServiceOwnershipAndConfiguration(t *testing.T) {
	f := newNotificationHostFixture(t)
	r, err := composeMemory(context.Background(), f.store, BootOptions{Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	actor, err := f.tokens.Authenticate(context.Background(), f.token)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := workspaces.New(f.store).Create(context.Background(), "Memory fixture", t.TempDir(), actor.EffectiveUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	in := memory.DefaultNewMemory()
	in.Scope = memory.Workspace
	in.Body = "shared actual memory"
	saved, err := r.service.Save(context.Background(), workspace.ID, "u", []memory.NewMemory{in})
	if err != nil || len(saved) != 1 {
		t.Fatal(saved, err)
	}
	if r.store != f.store || r.directory != f.dir {
		t.Fatal("memory owner replaced actual Store/profile")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("memory closed borrowed Store", err)
	}
	for _, env := range [][]string{{"OTTO_MEMORY_REMOTE_URL=https://example.invalid", "OTTO_MEMORY_REMOTE_TOKEN=synthetic"}, {"OTTO_MEMORY_VAULT_DIR=" + t.TempDir()}} {
		got, err := composeMemory(context.Background(), f.store, BootOptions{Environment: env})
		if err != nil || got == nil {
			t.Fatal("implemented source backend failed construction", err)
		}
		got.Close()
	}
	// Source checks presence, not trimmed content, before enabling local vault:
	// a present empty remote URL suppresses the vault branch.
	local, err := composeMemory(context.Background(), f.store, BootOptions{Environment: []string{"OTTO_MEMORY_REMOTE_URL=", "OTTO_MEMORY_VAULT_DIR=" + t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	local.Close()
}

func TestSharedMemoryHostCloseJoinsCanceledWarmupBeforeBorrowedStore(t *testing.T) {
	f := newNotificationHostFixture(t)
	locked := make(chan struct{})
	release := make(chan struct{})
	writerDone := make(chan error, 1)
	go func() {
		writerDone <- f.store.WithWrite(context.Background(), func(*sql.Tx) error { close(locked); <-release; return nil })
	}()
	<-locked
	defer func() {
		close(release)
		if err := <-writerDone; err != nil {
			t.Error(err)
		}
	}()
	r, err := composeMemory(context.Background(), f.store, BootOptions{Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Memory Close did not cancel/join warmup")
	}
	select {
	case <-r.warmed:
	default:
		t.Fatal("warmup outlived Close")
	}
	if r.available(f.store) {
		t.Fatal("closed Memory owner admitted borrower")
	}
	if err := f.store.Reader.Ping(); err != nil {
		t.Fatal("borrowed Store closed", err)
	}
}

func TestSharedMemoryHostValidationMarkerBeforeFTSOrActivation(t *testing.T) {
	f := newNotificationHostFixture(t)
	if err := os.WriteFile(filepath.Join(f.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("owned fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := composeMemory(context.Background(), f.store, BootOptions{Environment: []string{}}); err == nil || r != nil {
		t.Fatal("validation profile activated", err)
	}
	var count int
	if err := f.store.Reader.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='memories_fts'").Scan(&count); err != nil || count != 0 {
		t.Fatal("FTS DDL preceded migration refusal", count, err)
	}
	if _, err := composeMemory(nil, f.store, BootOptions{}); err == nil {
		t.Fatal("nil lifetime accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := composeMemory(ctx, f.store, BootOptions{}); err == nil {
		t.Fatal("canceled lifetime accepted")
	}
}
