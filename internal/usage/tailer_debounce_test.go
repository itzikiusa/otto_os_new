package usage

import (
	"bytes"
	"context"
	"otto/internal/usage/tailer"
	"testing"
	"time"
)

func driveUsageDebounce(t *testing.T, engine *Engine, clock *usageClock, callback func(tailer.WatchBatch), path string) {
	t.Helper()
	before, err := engine.IngestionCheckpoint(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	callback(tailer.WatchBatch{Paths: []string{path}})
	clock.next(t, tailer.FSDebounce)
	if clock.activeCount() != 1 {
		t.Fatal("scan timer remained armed during debounce")
	}
	clock.advance(tailer.FSDebounce - time.Nanosecond)
	after, err := engine.IngestionCheckpoint(context.Background())
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("journal changed before complete source debounce", err)
	}
	if n, err := engine.PendingIngestion(context.Background()); err != nil || n != 0 {
		t.Fatal("source spend admitted before debounce", n, err)
	}
	clock.advance(time.Nanosecond)
	// The actual ScanPaths and durable commit finish BEFORE this next timer.
	clock.next(t, tailer.ScanInterval)
}
