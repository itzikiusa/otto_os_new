package gitservice

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type fixtureWatchStream struct {
	mu     sync.Mutex
	closed bool
}

func (s *fixtureWatchStream) Close() error { s.mu.Lock(); s.closed = true; s.mu.Unlock(); return nil }
func TestWatchFilteringTouchedPathsAndAdaptiveGap(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	gitdir := filepath.Join(root, ".git")
	os.MkdirAll(filepath.Join(gitdir, "objects"), 0700)
	os.MkdirAll(filepath.Join(root, "target"), 0700)
	os.WriteFile(filepath.Join(root, ".gitignore"), []byte("target/\n"), 0600)
	filter := newWatchFilter(root, gitdir)
	for _, name := range []string{".git/objects/x", "node_modules/a", "target/a"} {
		if filter.relevant(filepath.Join(root, name)) {
			t.Error("noise", name)
		}
	}
	for _, name := range []string{".git/index", ".git/refs/heads/main", "app.go"} {
		if !filter.relevant(filepath.Join(root, name)) {
			t.Error("missing", name)
		}
	}
	if WatchEventGap(0) != 400*time.Millisecond || WatchEventGap(time.Second) != 2*time.Second || WatchEventGap(4*time.Second) != 5*time.Second {
		t.Fatal("adaptive gap")
	}
	touched := watchTouched{}
	touched.note(root, gitdir, filepath.Join(root, "a"))
	touched.note(root, gitdir, filepath.Join(root, "a"))
	if len(touched.paths) != 1 {
		t.Fatal("dedup")
	}
	touched.note(root, gitdir, filepath.Join(gitdir, "refs/remotes/origin/main"))
	if touched.any {
		t.Fatal("neutral remote ref")
	}
	touched.note(root, gitdir, filepath.Join(gitdir, "index"))
	if !touched.any {
		t.Fatal("index should invalidate all")
	}
}
func TestWatchCoordinationFiltersAndOwnsShutdown(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, ".git"), 0700)
	events := make(chan WatchChange, 4)
	var feed func(WatchBatch)
	stream := &fixtureWatchStream{}
	watchers := NewRepoWatchers(context.Background(), WatchOptions{Open: func(paths []string, callback func(WatchBatch)) (WatchStream, error) {
		feed = callback
		return stream, nil
	}, Emit: func(change WatchChange) { events <- change }})
	if err := watchers.Touch("r", "w", root, filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	feed(WatchBatch{Paths: []string{filepath.Join(root, "node_modules/a")}})
	select {
	case <-events:
		t.Fatal("ignored emitted")
	case <-time.After(180 * time.Millisecond):
	}
	feed(WatchBatch{Paths: []string{filepath.Join(root, "file")}})
	feed(WatchBatch{Paths: []string{filepath.Join(root, "file")}})
	select {
	case event := <-events:
		if event.RepoID != "r" || event.Paths == nil || len(*event.Paths) != 1 || (*event.Paths)[0] != "file" {
			t.Fatalf("%+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("no event")
	}
	feed(WatchBatch{Rescan: true})
	select {
	case event := <-events:
		if event.Paths != nil {
			t.Fatal("rescan precise")
		}
	case <-time.After(time.Second):
		t.Fatal("no rescan")
	}
	watchers.Close()
	stream.mu.Lock()
	closed := stream.closed
	stream.mu.Unlock()
	if !closed {
		t.Fatal("stream not closed")
	}
	feed(WatchBatch{Rescan: true})
	select {
	case <-events:
		t.Fatal("event after close")
	case <-time.After(180 * time.Millisecond):
	}
}
func TestWatchRegistryEvictsLeastRecentAndExpiresOnlyOwnedStreams(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	streams := []*fixtureWatchStream{}
	watchers := NewRepoWatchers(context.Background(), WatchOptions{Open: func([]string, func(WatchBatch)) (WatchStream, error) {
		stream := &fixtureWatchStream{}
		streams = append(streams, stream)
		return stream, nil
	}})
	defer watchers.Close()
	for i := 0; i < 33; i++ {
		if err := watchers.Touch(fmt.Sprint(i), "w", root, ""); err != nil {
			t.Fatal(err)
		}
	}
	if len(watchers.entries) != 32 || !streams[0].closed {
		t.Fatal("registry cap/oldest retention")
	}
	watchers.mu.Lock()
	watchers.entries["1"].lastTouch = time.Now().Add(-16 * time.Minute)
	watchers.mu.Unlock()
	if err := watchers.Touch("32", "w", root, ""); err != nil {
		t.Fatal(err)
	}
	if !streams[1].closed || len(watchers.entries) != 31 {
		t.Fatal("expired stream retained")
	}
}
