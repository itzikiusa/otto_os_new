package filecache

import (
	"context"
	"errors"
	"os"
	"otto/internal/core"
	"otto/internal/transcript"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func fixture(t *testing.T) (*Cache, Key) {
	t.Helper()
	c := New(context.Background())
	t.Cleanup(c.Close)
	p := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(p, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return c, Key{Root: t.TempDir(), Path: p, Provider: transcript.ProviderClaude}
}
func TestReuseAppendReplacementSidecars(t *testing.T) {
	c, k := fixture(t)
	var n int
	build := func() (*Snapshot, error) { n++; return &Snapshot{}, nil }
	a, e := c.Get(context.Background(), k, build)
	if e != nil {
		t.Fatal(e)
	}
	b, e := c.Get(context.Background(), k, build)
	if e != nil || a != b || n != 1 {
		t.Fatalf("reuse %v %d", e, n)
	}
	f, _ := os.OpenFile(k.Path, os.O_APPEND|os.O_WRONLY, 0600)
	f.WriteString("{}\n")
	f.Close()
	c.Get(context.Background(), k, build)
	if n != 2 {
		t.Fatal(n)
	}
	tmp := k.Path + ".new"
	os.WriteFile(tmp, []byte("{}\n{}\n"), 0600)
	os.Rename(tmp, k.Path)
	c.Get(context.Background(), k, build)
	if n != 3 {
		t.Fatal(n)
	}
	dir := transcript.SubagentsDir(k.Path)
	os.MkdirAll(*dir, 0700)
	os.WriteFile(filepath.Join(*dir, "agent-x.meta.json"), []byte("{}"), 0600)
	c.Get(context.Background(), k, build)
	if n != 4 {
		t.Fatal(n)
	}
}
func TestCanceledWaiterKeepsActualWorkerAndCoalesces(t *testing.T) {
	c, k := fixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	started, release := make(chan struct{}), make(chan struct{})
	var n atomic.Int32
	done := make(chan error, 1)
	go func() {
		_, e := c.Get(ctx, k, func() (*Snapshot, error) { n.Add(1); close(started); <-release; return &Snapshot{}, nil })
		done <- e
	}()
	<-started
	cancel()
	if e := <-done; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	second := make(chan error, 1)
	go func() {
		_, e := c.Get(context.Background(), k, func() (*Snapshot, error) { n.Add(1); return &Snapshot{}, nil })
		second <- e
	}()
	close(release)
	if e := <-second; e != nil || n.Load() != 1 {
		t.Fatalf("%v calls %d", e, n.Load())
	}
}
func TestAppendDuringBuildNotCachedAndReplacementRejected(t *testing.T) {
	c, k := fixture(t)
	n := 0
	build := func() (*Snapshot, error) {
		n++
		f, _ := os.OpenFile(k.Path, os.O_APPEND|os.O_WRONLY, 0600)
		f.WriteString("x\n")
		f.Close()
		return &Snapshot{}, nil
	}
	for range 2 {
		if _, e := c.Get(context.Background(), k, build); e != nil {
			t.Fatal(e)
		}
	}
	if n != 2 {
		t.Fatal(n)
	}
	_, e := c.Get(context.Background(), k, func() (*Snapshot, error) {
		os.Remove(k.Path)
		os.WriteFile(k.Path, []byte("replacement\n"), 0600)
		return &Snapshot{}, nil
	})
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict {
		t.Fatalf("replacement %v", e)
	}
}
func TestSweepAndWorkerErrors(t *testing.T) {
	c, k := fixture(t)
	c.now = func() time.Time { return time.Unix(0, 0) }
	c.Get(context.Background(), k, func() (*Snapshot, error) { return &Snapshot{}, nil })
	c.now = func() time.Time { return time.Unix(121, 0) }
	if c.Sweep() != 1 {
		t.Fatal("idle retention")
	}
	_, e := c.Get(context.Background(), k, func() (*Snapshot, error) {
		return nil, core.Error{Kind: core.PayloadTooLarge, Detail: "fixture budget"}
	})
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Internal || ce.Detail != "payload too large: fixture budget" {
		t.Fatalf("source flattened error %v", e)
	}
	_, e = c.Get(context.Background(), k, func() (*Snapshot, error) { panic("fixture panic") })
	if e == nil {
		t.Fatal("panic lost")
	}
	if _, e = c.Get(context.Background(), k, func() (*Snapshot, error) { return &Snapshot{}, nil }); e != nil {
		t.Fatal(e)
	}
}
func TestInvalidTarget(t *testing.T) {
	c, k := fixture(t)
	k.Sub = "../escape"
	_, e := c.Get(context.Background(), k, nil)
	if e == nil {
		t.Fatal("bad sub admitted")
	}
	k.Sub = ""
	k.Path = filepath.Dir(k.Path)
	_, e = c.Get(context.Background(), k, nil)
	if e == nil {
		t.Fatal("directory admitted")
	}
}

func TestAdmissionRejectsNinthPendingAndWaiter(t *testing.T) {
	c, k := fixture(t)
	release := make(chan struct{})
	done := make(chan error, MaxPending+MaxWaiters)
	started := make(chan struct{}, 2)
	build := func() (*Snapshot, error) { started <- struct{}{}; <-release; return &Snapshot{}, nil }
	keys := []Key{k}
	for i := 1; i < MaxPending; i++ {
		p := filepath.Join(t.TempDir(), "session.jsonl")
		os.WriteFile(p, []byte("{}\n"), 0600)
		kk := k
		kk.Path = p
		keys = append(keys, kk)
	}
	for _, kk := range keys {
		go func(kk Key) { _, e := c.Get(context.Background(), kk, build); done <- e }(kk)
	}
	<-started
	<-started
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.entries) == MaxPending })
	ninth := k
	ninth.Root = "other-root"
	if _, e := c.Get(context.Background(), ninth, build); e == nil {
		t.Fatal("ninth pending admitted")
	}
	for range MaxWaiters - 1 {
		go func() { _, e := c.Get(context.Background(), k, build); done <- e }()
	}
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.entries[k].waiters == MaxWaiters })
	if _, e := c.Get(context.Background(), k, build); e == nil {
		t.Fatal("ninth waiter admitted")
	}
	// The two actual builders hold global permits despite any waiting consumers.
	if len(workers) != 2 {
		t.Fatalf("workers %d", len(workers))
	}
	// Replace build's notification channel so queued builders cannot block sending.
	for range MaxPending - 2 {
		go func() { <-started }()
	}
	close(release)
	for range MaxPending + MaxWaiters - 1 {
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
}
func waitFor(t *testing.T, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !predicate() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for cache state")
		}
		time.Sleep(time.Millisecond)
	}
}
func TestCountLRUAndOversizeRetention(t *testing.T) {
	c, k := fixture(t)
	for i := 0; i < MaxEntries+1; i++ {
		kk := k
		kk.Root = string(rune('a' + i))
		if _, e := c.Get(context.Background(), kk, func() (*Snapshot, error) { return &Snapshot{}, nil }); e != nil {
			t.Fatal(e)
		}
	}
	c.mu.Lock()
	n := len(c.entries)
	oldKey := k
	oldKey.Root = "a"
	_, old := c.entries[oldKey]
	c.mu.Unlock()
	if n != MaxEntries || old {
		t.Fatalf("LRU count %d oldest %v", n, old)
	}
	title := string(make([]byte, MaxEntryBytes/2))
	kk := k
	kk.Root = "oversized"
	if _, e := c.Get(context.Background(), kk, func() (*Snapshot, error) { return &Snapshot{Folded: transcript.Folded{Title: &title}}, nil }); e != nil {
		t.Fatal(e)
	}
	c.mu.Lock()
	_, retained := c.entries[kk]
	c.mu.Unlock()
	if retained {
		t.Fatal("oversized snapshot retained")
	}
}

func TestCloseReleasesReadyAndFencesLatePublication(t *testing.T) {
	c, k := fixture(t)
	if _, e := c.Get(context.Background(), k, func() (*Snapshot, error) { return &Snapshot{}, nil }); e != nil {
		t.Fatal(e)
	}
	c.Close()
	c.mu.Lock()
	retained := len(c.entries)
	c.mu.Unlock()
	if retained != 0 {
		t.Fatalf("closed cache retains %d entries", retained)
	}
	if _, e := c.Get(context.Background(), k, nil); !errors.Is(e, context.Canceled) {
		t.Fatalf("closed admission %v", e)
	}
}

func TestCacheRawSymlinkParentSidecarInvalidation(t *testing.T) {
	c, k := fixture(t)
	base := t.TempDir()
	actual := filepath.Join(base, "actual")
	child := filepath.Join(actual, "child")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(child, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(actual, "sid.jsonl"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	side := filepath.Join(actual, "sid", "subagents")
	if err := os.MkdirAll(side, 0700); err != nil {
		t.Fatal(err)
	}
	meta := filepath.Join(side, "agent-x.meta.json")
	if err := os.WriteFile(meta, []byte(`{"description":"before"}`), 0600); err != nil {
		t.Fatal(err)
	}
	k.Path = link + "/../sid.jsonl"
	n := 0
	build := func() (*Snapshot, error) { n++; return &Snapshot{}, nil }
	for range 2 {
		if _, err := c.Get(context.Background(), k, build); err != nil {
			t.Fatal(err)
		}
	}
	if n != 1 {
		t.Fatal("not cached", n)
	}
	if err := os.WriteFile(meta, []byte(`{"description":"after changed size"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(context.Background(), k, build); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("sidecar change not invalidated: %d", n)
	}
}

func TestCloseJoinsCanceledWaiterJobAndConcurrentClosers(t *testing.T) {
	c, k := fixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	waiter := make(chan error, 1)
	go func() {
		_, err := c.Get(ctx, k, func() (*Snapshot, error) { close(started); <-release; return &Snapshot{}, nil })
		waiter <- err
	}()
	<-started
	cancel()
	if err := <-waiter; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	a, b := make(chan struct{}), make(chan struct{})
	go func() { c.Close(); close(a) }()
	go func() { c.Close(); close(b) }()
	early := false
	select {
	case <-a:
		early = true
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	for _, done := range []chan struct{}{a, b} {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("Close did not join/release")
		}
	}
	if early {
		t.Fatal("Close returned while actual detached fold job still owned its worker permit")
	}
	if _, err := c.Get(context.Background(), k, func() (*Snapshot, error) { t.Fatal("closed build admitted"); return nil, nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestParentCancellationAndCloseDoNotRecursivelyDeadlock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := New(ctx)
	cancel()
	done := make(chan struct{})
	go func() { c.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("parent cancellation recursively blocked Close")
	}
}
