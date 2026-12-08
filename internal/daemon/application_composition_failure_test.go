package daemon

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/usage/tailer"
)

// This is the real Usage watch seam, not a substitute application closer. A
// blocked watcher Close proves constructor rollback joins an acquired owner
// before reporting failure, while the application still borrows the Store.
type compositionFailureWatch struct {
	ready     chan struct{}
	readyOnce sync.Once
	entered   chan struct{}
	release   chan struct{}
	closed    atomic.Int32
}

func (w *compositionFailureWatch) EnsureRoots([]string) {
	w.readyOnce.Do(func() { close(w.ready) })
}
func (w *compositionFailureWatch) Close() error {
	close(w.entered)
	<-w.release
	w.closed.Add(1)
	return nil
}

func TestApplicationCompositionFailureJoinsAcquiredUsageOwner(t *testing.T) {
	for _, point := range []string{"database", "assets"} {
		t.Run(point, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			store, err := featureFixtureStore(ctx, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			options := privateFixtureBootOptions(t)
			options.apiOrigin = "http://127.0.0.1:65535"
			watch := &compositionFailureWatch{ready: make(chan struct{}), entered: make(chan struct{}), release: make(chan struct{})}
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(watch.release) }) }
			defer release()
			var acquired atomic.Int32
			options.Usage.WatchFactory = func(func(tailer.WatchBatch)) (tailer.WatchStream, error) {
				acquired.Add(1)
				return watch, nil
			}
			// EnsureRoots runs after the real tailer owns and defers Close on
			// this watcher. Hold only this fixture before the failure seam.
			options.afterUsageStart = func() {
				select {
				case <-watch.ready:
				case <-ctx.Done():
					t.Error("real usage owner was not acquired before constructor failure", ctx.Err())
				}
			}
			want := "SQL worker path must be absolute"
			if point == "database" {
				// Existing constructor validation fails after Usage was acquired.
				options.SQLWorkerPath = "relative-worker-is-invalid"
			} else {
				// Existing asset-directory seam fails after the later MCP owner.
				options.UIAssetDir = filepath.Join(t.TempDir(), "missing-assets")
				want = "open UI assets:"
			}
			type result struct {
				app *application
				err error
			}
			returned := make(chan result, 1)
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				app, err := newApplication(ctx, store, options)
				returned <- result{app, err}
			}()
			defer func() {
				release()
				cancel()
				select {
				case <-finished:
				case <-time.After(5 * time.Second):
					t.Error("failed constructor cleanup did not join")
				}
			}()
			select {
			case <-watch.entered:
			case result := <-returned:
				if result.app != nil {
					release()
					result.app.Close()
				}
				t.Fatal("constructor returned without joining acquired usage watcher", result.err)
			case <-ctx.Done():
				t.Fatal("constructor failed to reach acquired usage cleanup", ctx.Err())
			}
			if acquired.Load() != 1 || watch.closed.Load() != 0 {
				t.Fatal("expected one acquired, still-blocked watcher", acquired.Load(), watch.closed.Load())
			}
			select {
			case result := <-returned:
				t.Fatal("constructor returned before watcher Close joined", result.err)
			default:
			}
			if err := store.Reader.PingContext(ctx); err != nil {
				t.Fatal("rollback closed borrowed Store before watcher join", err)
			}
			release()
			select {
			case result := <-returned:
				if result.app != nil {
					release()
					result.app.Close()
					t.Fatal("failure seam unexpectedly composed application")
				}
				if result.err == nil || !strings.Contains(result.err.Error(), want) {
					t.Fatal("wrong constructor failure", result.err, "want", want)
				}
			case <-ctx.Done():
				t.Fatal("constructor did not finish after watcher joined", ctx.Err())
			}
			if watch.closed.Load() != 1 {
				t.Fatal("acquired watcher was not joined exactly once", watch.closed.Load())
			}
			if err := store.Reader.PingContext(ctx); err != nil {
				t.Fatal("failed construction closed borrowed Store", err)
			}
		})
	}
}
