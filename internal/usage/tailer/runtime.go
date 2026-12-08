package tailer

import (
	"context"
	"errors"
	"os"
	"otto/internal/usage/reportmodel"
	"path/filepath"
	"sync"
	"time"
)

// WatchBatch is a provider-independent notification; access notifications are
// discarded before extension filtering, matching source notify semantics.
type WatchBatch struct {
	Paths          []string
	Rescan, Access bool
}
type WatchStream interface {
	EnsureRoots([]string)
	Close() error
}
type WatchFactory func(func(WatchBatch)) (WatchStream, error)

func filterWatch(batch WatchBatch) ([]string, bool) {
	if batch.Access {
		return nil, false
	}
	out := []string{}
	for _, p := range batch.Paths {
		switch filepath.Ext(p) {
		case ".jsonl", ".db", ".db-wal":
			out = append(out, p)
		}
	}
	return out, batch.Rescan
}

type Handle struct {
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
	err    error
}

// Close cancels and joins the loop, its watcher callbacks and the final journal
// flush. It is idempotent and never leaves store users behind the caller.
func (h *Handle) Close() error { h.once.Do(h.cancel); <-h.done; return h.err }
func (t *UsageTailer) Start(parent context.Context) *Handle {
	ctx, cancel := context.WithCancel(parent)
	h := &Handle{cancel: cancel, done: make(chan struct{})}
	go func() { defer close(h.done); h.err = t.run(ctx) }()
	return h
}
func (t *UsageTailer) run(ctx context.Context) error {
	if t.opts.Sink == nil {
		return errors.New("usage tailer requires ingestion sink")
	}
	backoff := 5 * time.Second
	for {
		if ctx.Err() != nil {
			return nil
		}
		err := t.Initialize(ctx)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return nil
		}
		var corrupt *corruptCheckpoint
		if errors.As(err, &corrupt) {
			cause := "the usage journal checkpoint is corrupt: " + corrupt.Error()
			t.opts.Sink.SetTailerStatus(reportmodel.TailerStatus{State: reportmodel.Stopped, Cause: &cause})
			return err
		}
		cause := err.Error()
		t.opts.Sink.SetTailerStatus(reportmodel.TailerStatus{State: reportmodel.Retrying, Cause: &cause})
		timer := t.clock.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C():
		}
		backoff = min(backoff*2, 300*time.Second)
	}
	t.opts.Sink.SetTailerStatus(reportmodel.TailerStatus{State: reportmodel.Running})
	wake := make(chan struct{}, 1)
	var dirtyMu sync.Mutex
	dirty := map[string]bool{}
	rescan := false
	receive := func(batch WatchBatch) {
		paths, full := filterWatch(batch)
		if len(paths) == 0 && !full {
			return
		}
		dirtyMu.Lock()
		for _, p := range paths {
			dirty[p] = true
		}
		rescan = rescan || full
		dirtyMu.Unlock()
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	factory := t.opts.WatchFactory
	if factory == nil {
		factory = OpenNativeWatch
	}
	watch, _ := factory(receive)
	if watch != nil {
		defer watch.Close()
	}
	var lastFull time.Time
	flush := func() error {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.releaseHeld(func(string) bool { return true })
		return t.persist(context.WithoutCancel(ctx))
	}
	for {
		if ctx.Err() != nil {
			return flush()
		}
		if watch != nil {
			t.mu.Lock()
			roots := t.roots.AllDirs()
			roots = append(roots, filepath.Join(t.grokRoot, "sessions"))
			roots = append(roots, t.agyRoots()...)
			t.mu.Unlock()
			watch.EnsureRoots(roots)
		}
		dirtyMu.Lock()
		paths := make([]string, 0, len(dirty))
		for p := range dirty {
			paths = append(paths, p)
		}
		full := rescan
		dirty = map[string]bool{}
		rescan = false
		dirtyMu.Unlock()
		if watch == nil || full || lastFull.IsZero() || t.now().Sub(lastFull) >= ReconcileInterval {
			lastFull = t.now()
			_ = t.ScanOnce(ctx)
		} else {
			_ = t.ScanPaths(ctx, paths)
		}
		timeout := ScanInterval
		t.mu.Lock()
		held := len(t.held) > 0
		t.mu.Unlock()
		if watch != nil && !held {
			timeout = max(time.Duration(0), ReconcileInterval-t.now().Sub(lastFull))
		}
		timeout = min(timeout, ScanInterval)
		timer := t.clock.NewTimer(timeout)
		select {
		case <-ctx.Done():
			timer.Stop()
			return flush()
		case <-timer.C():
		case <-wake:
			timer.Stop()
			debounce := t.clock.NewTimer(FSDebounce)
			select {
			case <-ctx.Done():
				debounce.Stop()
				return flush()
			case <-debounce.C():
			}
		}
	}
}

// Only existing directories are registered, and a failed root registration is
// retried on subsequent passes, as in the source recommended watcher.
func watchableRoot(root string) bool { md, err := os.Stat(root); return err == nil && md.IsDir() }
