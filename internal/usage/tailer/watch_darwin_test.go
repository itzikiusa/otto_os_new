//go:build darwin && cgo && !otto_no_fsevents && otto_usage_fsevents

package tailer

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Opt-in actual private-root native test. The coordinator owns execution;
// portable/injected watcher tests do not substitute for this OS assertion.
func TestSourceFSEventsWatcherReportsNewTranscripts(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hits := make(chan WatchBatch, 64)
	watch, err := OpenNativeWatch(func(batch WatchBatch) {
		select {
		case hits <- batch:
		default:
		}
	})
	if err != nil {
		t.Skipf("source polling fallback: %v", err)
	}
	defer watch.Close()
	watch.EnsureRoots([]string{root})
	time.Sleep(300 * time.Millisecond)
	path := filepath.Join(root, "s.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(10 * time.Second)
	for {
		select {
		case batch := <-hits:
			paths, rescan := filterWatch(batch)
			if rescan {
				return
			}
			for _, p := range paths {
				if p == path {
					return
				}
			}
		case <-timeout:
			t.Fatal("no FSEvent for private transcript")
		}
	}
}
