package githttp

import (
	"context"
	"os"
	"otto/internal/events"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type httpFixtureWatch struct {
	mu     sync.Mutex
	closed bool
}

func (w *httpFixtureWatch) Close() error { w.mu.Lock(); w.closed = true; w.mu.Unlock(); return nil }
func TestStatusArmsWatcherPublishesAndInvalidatesMemoAndUnregisterStops(t *testing.T) {
	t.Parallel()
	var feed func(gitservice.WatchBatch)
	stream := &httpFixtureWatch{}
	f := fixtureHTTP(t, func(o *Options) {
		o.WatchOpen = func(paths []string, callback func(gitservice.WatchBatch)) (gitservice.WatchStream, error) {
			feed = callback
			return stream, nil
		}
	})
	repo := register(t, f)
	subscription := f.handler.o.Events.Subscribe()
	defer subscription.Close()
	path := "/api/v1/repos/" + repo.ID + "/status"
	first := request(t, f, "GET", path, "", "")
	if first.Code != 200 || feed == nil {
		t.Fatalf("arm %d %s", first.Code, first.Body.String())
	}
	warm := request(t, f, "GET", path, "", "")
	if warm.Header().Get("x-otto-status-cache") != "hit" {
		t.Fatal("no warm memo")
	}
	if err := os.WriteFile(filepath.Join(f.root, "actual-file"), []byte("fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(f.root)
	if err != nil {
		t.Fatal(err)
	}
	feed(gitservice.WatchBatch{Paths: []string{filepath.Join(root, "actual-file")}})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	event, err := subscription.Recv(ctx)
	if err != nil {
		t.Fatal(err)
	}
	changed, ok := event.(*events.RepoStatusChanged)
	if !ok {
		if value, ok := event.(events.RepoStatusChanged); ok {
			changed = &value
		} else {
			t.Fatalf("event %T", event)
		}
	}
	if changed.RepoID != repo.ID || changed.Paths == nil || len(*changed.Paths) != 1 || (*changed.Paths)[0] != "actual-file" {
		t.Fatalf("event %+v", changed)
	}
	fresh := request(t, f, "GET", path, "", "")
	if fresh.Code != 200 || fresh.Header().Get("x-otto-status-cache") != "miss" || !strings.Contains(fresh.Body.String(), "actual-file") {
		t.Fatalf("stale %d %s", fresh.Code, fresh.Body.String())
	}
	removed := request(t, f, "DELETE", "/api/v1/repos/"+repo.ID, "", "")
	stream.mu.Lock()
	closed := stream.closed
	stream.mu.Unlock()
	if removed.Code != 204 || !closed {
		t.Fatalf("stream survived unregister %d", removed.Code)
	}
}
