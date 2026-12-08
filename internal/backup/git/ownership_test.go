//go:build !otto_git_plugin_only

package backupgit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClosedPathspecIsRemovedOnlyWhileStillOwned(t *testing.T) {
	f, e := os.CreateTemp(t.TempDir(), "pathspec-")
	if e != nil {
		t.Fatal(e)
	}
	name := f.Name()
	cleanup := cleanupOwnedTemp(f)
	f.Close()
	cleanup()
	if _, e = os.Stat(name); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("owned closed pathspec leaked", e)
	}
}
func TestRepositoryLockCanceledWaitAndRegistryRetirement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repo")
	release, e := lockRepository(context.Background(), path)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		release, e := lockRepository(ctx, path)
		if release != nil {
			release()
		}
		done <- e
	}()
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled lock stayed blocked")
	}
	release()
	locks.Lock()
	_, exists := locks.entries[path]
	locks.Unlock()
	if exists {
		t.Fatal("inactive repository lock retained")
	}
}

func TestPathspecCleanupPreservesReplacement(t *testing.T) {
	f, e := os.CreateTemp(t.TempDir(), "pathspec-")
	if e != nil {
		t.Fatal(e)
	}
	cleanup := cleanupOwnedTemp(f)
	name := f.Name()
	defer f.Close()
	if e = os.Rename(name, name+".owned"); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(name, []byte("user arrival"), 0600); e != nil {
		t.Fatal(e)
	}
	cleanup()
	b, e := os.ReadFile(name)
	if e != nil || string(b) != "user arrival" {
		t.Fatal("replacement removed", e)
	}
}
