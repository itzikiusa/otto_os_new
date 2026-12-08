//go:build darwin && cgo && !otto_no_fsevents

package gitservice

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeFSEventsPrivateTreeAndShutdown(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("target/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	os.Mkdir(filepath.Join(root, "target"), 0700)
	received := make(chan WatchChange, 16)
	watchers := NewRepoWatchers(context.Background(), WatchOptions{Emit: func(change WatchChange) { received <- change }})
	defer watchers.Close()
	if err := watchers.Touch("private-repo", "private-workspace", root, filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file.go"), []byte("package fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case change := <-received:
		if change.RepoID != "private-repo" || change.WorkspaceID != "private-workspace" {
			t.Fatalf("%+v", change)
		}
		if change.Paths != nil {
			found := false
			for _, path := range *change.Paths {
				found = found || path == "file.go"
			}
			if !found {
				t.Fatalf("missing changed path %+v", change)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("actual FSEvents edit never arrived")
	}
	watchers.Close()
	if err := os.WriteFile(filepath.Join(root, "after-close.go"), []byte("done\n"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-received:
		t.Fatalf("event after owned shutdown %+v", event)
	case <-time.After(250 * time.Millisecond):
	}
}
