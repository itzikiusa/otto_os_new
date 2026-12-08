package vault

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceWatchIndexablePathsAndLateOverflowWake(t *testing.T) {
	eng, _ := engineFixture(t)
	for path, want := range map[string]string{"/v/a.md": "a.md", "/v/d/b.png": "d/b.png", "/v/.otto-history/x/meta.json": "", "/v/d/.a.md.otto-tmp-1": "", "/v/node_modules/x.md": "", "/elsewhere/a.md": "", "/v": "", "/v//d/./b.md": "d/b.md", "/v/../secret": ""} {
		got := eng.indexableRel("/v", path)
		if got != want {
			t.Fatal(path, got, want)
		}
	}
	ch := make(chan watchTouch, 1)
	overflow := &atomic.Bool{}
	ch <- watchTouch{}
	select {
	case ch <- watchTouch{rescan: true}:
		t.Fatal("queue should be full")
	default:
	}
	<-ch
	if overflow.Swap(false) {
		t.Fatal("premature overflow")
	}
	requestRescan(ch, overflow)
	if !overflow.Load() {
		t.Fatal("lost late overflow")
	}
	select {
	case item := <-ch:
		if !item.rescan {
			t.Fatal("wrong wake")
		}
	default:
		t.Fatal("late overflow failed to wake consumer")
	}
}
func TestSourceWatchDirectoryAndFileSignatureChecks(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Watch", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	before := eng.generation(v.ID).Load()
	p := []string{"new-empty"}
	if e = os.Mkdir(filepath.Join(root, p[0]), 0700); e != nil {
		t.Fatal(e)
	}
	if !eng.touchedPathsDiffer(ctx, v.ID, root, p) {
		t.Fatal("new empty directory ignored")
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	if eng.generation(v.ID).Load() == before || eng.touchedPathsDiffer(ctx, v.ID, root, p) {
		t.Fatal("directory snapshot not published")
	}
	if e = os.Remove(filepath.Join(root, p[0])); e != nil {
		t.Fatal(e)
	}
	if !eng.touchedPathsDiffer(ctx, v.ID, root, p) {
		t.Fatal("removed empty directory ignored")
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	if eng.touchedPathsDiffer(ctx, v.ID, root, p) {
		t.Fatal("missing directory remains dirty")
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, "own.md", "# Own write", nil); e != nil {
		t.Fatal(e)
	}
	if eng.touchedPathsDiffer(ctx, v.ID, root, []string{"own.md"}) {
		t.Fatal("self write triggers scan")
	}
	if e = os.WriteFile(filepath.Join(root, "own.md"), []byte("# External edit longer"), 0600); e != nil {
		t.Fatal(e)
	}
	if !eng.touchedPathsDiffer(ctx, v.ID, root, []string{"own.md"}) {
		t.Fatal("external edit ignored")
	}
}
func TestSourceWatchContinuousEventsPublishBeforeQuietAndJoin(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Burst", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, "a.md", "# Before", nil); e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(root, "a.md"), []byte("# After external edit"), 0600); e != nil {
		t.Fatal(e)
	}
	loop, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := make(chan watchTouch, 16)
	done := make(chan struct{})
	go func() { defer close(done); eng.watchLoop(loop, v.ID, root, ch, &atomic.Bool{}) }()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(1800 * time.Millisecond)
	defer deadline.Stop()
	found := false
	for !found {
		select {
		case <-deadline.C:
			t.Fatal("continuous events starved actual index publication")
		case <-ticker.C:
			ch <- watchTouch{paths: []string{filepath.Join(root, "a.md")}}
			n, e := eng.store.NoteMeta(ctx, v.ID, "a.md")
			found = e == nil && n.Title == "After external edit"
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watch loop not joined")
	}
}

func TestSourceWatchRescanConsumesOverflowAndRuntimeErrorFallsBack(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Flags", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	w := &vaultWatch{queue: make(chan watchTouch, 16)}
	w.healthy.Store(true)
	eng.mu.Lock()
	eng.watches = map[int64]*vaultWatch{v.ID: w}
	eng.mu.Unlock()
	if eng.staleAfter(v.ID) != 600 {
		t.Fatal("healthy freshness window")
	}
	eng.enqueueWatch(w, root, watchTouch{}, os.ErrPermission)
	if w.healthy.Load() || eng.staleAfter(v.ID) != 30 {
		t.Fatal("watch error did not restore polling")
	}
	eng.mu.Lock()
	delete(eng.watches, v.ID)
	eng.mu.Unlock()
	overflow := &atomic.Bool{}
	overflow.Store(true)
	ch := make(chan watchTouch, 1)
	ch <- watchTouch{rescan: true}
	close(ch)
	eng.watchLoop(ctx, v.ID, root, ch, overflow)
	if overflow.Load() {
		t.Fatal("rescan batch failed to consume overflow flag")
	}
	if eng.retiredWhileStarting(ctx, v.ID) {
		t.Fatal("live row incorrectly retired")
	}
	if e = eng.store.DeleteVault(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	if !eng.retiredWhileStarting(ctx, v.ID) {
		t.Fatal("unregistered row not retired")
	}
}
