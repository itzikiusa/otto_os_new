package designhall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/core"
)

func mustPut(t *testing.T, b *BlobStore, bytes []byte) string {
	t.Helper()
	s, e := b.Put(context.Background(), bytes)
	if e != nil {
		t.Fatal(e)
	}
	return s
}

func TestBlobGuardFIFOAdmissionDoesNotLetReadersPassWaitingGC(t *testing.T) {
	b := NewBlobStore(t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	first, e := b.ReferenceGuard(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer first.Release()
	f := first.fence
	writers, readers := make(chan *BlobGuard, 1), make(chan *BlobGuard, 1)
	var wg sync.WaitGroup
	start := func(write bool, out chan *BlobGuard) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var g *BlobGuard
			var e error
			if write {
				g, e = b.GCGuard(ctx)
			} else {
				g, e = b.ReferenceGuard(ctx)
			}
			if e == nil {
				out <- g
			}
		}()
	}
	defer func() {
		cancel()
		first.Release()
		wg.Wait()
		for _, ch := range []chan *BlobGuard{writers, readers} {
			select {
			case g := <-ch:
				g.Release()
			default:
			}
		}
	}()
	waitQueue := func(n int) {
		t.Helper()
		for {
			f.mu.Lock()
			count := len(f.queue)
			f.mu.Unlock()
			if count >= n {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("guard did not enter actual FIFO queue")
			default:
				runtime.Gosched()
			}
		}
	}
	start(true, writers)
	waitQueue(1)
	start(false, readers)
	waitQueue(2)
	select {
	case g := <-readers:
		g.Release()
		t.Fatal("reader bypassed waiting GC")
	default:
	}
	first.Release()
	var writer *BlobGuard
	select {
	case writer = <-writers:
	case <-ctx.Done():
		t.Fatal("waiting GC was starved")
	}
	defer writer.Release()
	select {
	case g := <-readers:
		g.Release()
		t.Fatal("reader entered while GC held")
	default:
	}
	writer.Release()
	select {
	case g := <-readers:
		g.Release()
	case <-ctx.Done():
		t.Fatal("reader did not follow GC")
	}
	wg.Wait()
	blobFences.Lock()
	_, retained := blobFences.roots[f.key]
	blobFences.Unlock()
	eq(t, retained, false)
}

type growingBlobContext struct {
	context.Context
	calls int
	grow  func()
}

func (c *growingBlobContext) Err() error {
	c.calls++
	if c.calls == 2 {
		c.grow()
	}
	return c.Context.Err()
}
func TestBlobReadBudgetSurvivesRealFileGrowthAndRemoveDoesNotRemoveDirectory(t *testing.T) {
	b := NewBlobStore(t.TempDir())
	sha := mustPut(t, b, []byte("one"))
	ctx := &growingBlobContext{Context: context.Background(), grow: func() {
		if e := os.WriteFile(filepath.Join(b.Root(), sha), []byte("one-more-than-budget"), 0600); e != nil {
			t.Error(e)
		}
	}}
	_, e := b.GetLimited(ctx, sha, 3)
	errKind(t, e, core.PayloadTooLarge)
	dirSHA := SHA256Hex([]byte("directory"))
	if e = os.Mkdir(filepath.Join(b.Root(), dirSHA), 0700); e != nil {
		t.Fatal(e)
	}
	_, e = b.Remove(context.Background(), dirSHA)
	errKind(t, e, core.Internal)
	info, e := os.Stat(filepath.Join(b.Root(), dirSHA))
	if e != nil || !info.IsDir() {
		t.Fatal("source remove_file must not remove a directory", e)
	}
}
func blobGet(t *testing.T, b *BlobStore, sha string) []byte {
	t.Helper()
	bytes, e := b.Get(context.Background(), sha)
	if e != nil {
		t.Fatal(e)
	}
	return bytes
}
func TestSourceBlobPutHealsTornBlob(t *testing.T) {
	b := NewBlobStore(filepath.Join(t.TempDir(), "blobs"))
	sha := SHA256Hex([]byte("hello world"))
	if e := os.MkdirAll(b.Root(), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(b.Root(), sha), []byte("hel"), 0600); e != nil {
		t.Fatal(e)
	}
	eq(t, mustPut(t, b, []byte("hello world")), sha)
	eq(t, blobGet(t, b, sha), []byte("hello world"))
	entries, e := os.ReadDir(b.Root())
	if e != nil {
		t.Fatal(e)
	}
	left := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".tmp-") {
			left++
		}
	}
	eq(t, left, 0)
}
func TestSourceBlobPutContentAddressedAndIdempotent(t *testing.T) {
	b := NewBlobStore(filepath.Join(t.TempDir(), "blobs"))
	ctx := context.Background()
	a := mustPut(t, b, []byte("hello"))
	other := mustPut(t, b, []byte("hello"))
	eq(t, a, other)
	eq(t, a, SHA256Hex([]byte("hello")))
	eq(t, blobGet(t, b, a), []byte("hello"))
	eq(t, b.Exists(ctx, a), true)
	entries, e := os.ReadDir(b.Root())
	if e != nil {
		t.Fatal(e)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	eq(t, names, []string{a})
	n, bytes := b.Usage(ctx)
	eq(t, []uint64{n, bytes}, []uint64{1, 5})
	removed, e := b.Remove(ctx, a)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, removed, true)
	removed, e = b.Remove(ctx, a)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, removed, false)
	n, bytes = b.Usage(ctx)
	eq(t, []uint64{n, bytes}, []uint64{0, 0})
	_, e = b.Get(ctx, a)
	errKind(t, e, core.NotFound)
}
func TestSourceBlobGCWaitsForReferencesAcrossAliases(t *testing.T) {
	root := filepath.Join(t.TempDir(), "blobs")
	if e := os.MkdirAll(root, 0700); e != nil {
		t.Fatal(e)
	}
	alias := root + "-alias"
	if e := os.Symlink(root, alias); e != nil {
		t.Fatal(e)
	}
	a, b := NewBlobStore(root), NewBlobStore(alias)
	ctx := context.Background()
	reference, e := a.ReferenceGuard(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer reference.Release()
	owned, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	type outcome struct {
		guard *BlobGuard
		err   error
	}
	gc := make(chan outcome, 1)
	joined := make(chan struct{})
	go func() { defer close(joined); g, err := b.GCGuard(owned); gc <- outcome{g, err} }()
	defer func() {
		stop()
		reference.Release()
		<-joined
		select {
		case out := <-gc:
			if out.guard != nil {
				out.guard.Release()
			}
		default:
		}
	}()
	// Source timeout polls the same pinned GC future without abandoning it.
	timedOut := false
	select {
	case out := <-gc:
		if out.guard != nil {
			out.guard.Release()
		}
		t.Fatal("GC did not wait for reference", out.err)
	case <-time.After(50 * time.Millisecond):
		timedOut = true
	}
	eq(t, timedOut, true)
	reference.Release()
	var held *BlobGuard
	select {
	case out := <-gc:
		if out.err != nil {
			t.Fatal(out.err)
		}
		held = out.guard
	case <-owned.Done():
		t.Fatal("same queued GC did not acquire")
	}
	defer held.Release()
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	_, e = a.ReferenceGuard(wait)
	cancel()
	eq(t, errors.Is(e, context.DeadlineExceeded), true)
	held.Release()
	again, e := a.ReferenceGuard(ctx)
	if e != nil {
		t.Fatal(e)
	}
	again.Release()
}
func TestSourceBlobRefusesNonSHANames(t *testing.T) {
	b := NewBlobStore(t.TempDir())
	_, e := b.Get(context.Background(), "../etc/passwd")
	eq(t, e != nil, true)
	eq(t, b.Exists(context.Background(), "ABC"), false)
	eq(t, IsSHA(SHA256Hex(nil)), true)
	eq(t, IsSHA(strings.ToUpper(SHA256Hex(nil))), false)
}
func TestSourceBlobBoundedAssetReadRejectsBeforeLargeAllocation(t *testing.T) {
	b := NewBlobStore(t.TempDir())
	sha := mustPut(t, b, []byte("12345"))
	_, e := b.GetLimited(context.Background(), sha, 4)
	errKind(t, e, core.PayloadTooLarge)
	bytes, e := b.GetLimited(context.Background(), sha, 5)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, bytes, []byte("12345"))
	// Sparse private fixture verifies the size check without allocating content.
	f, e := os.Create(filepath.Join(b.Root(), SHA256Hex([]byte("sparse"))))
	if e != nil {
		t.Fatal(e)
	}
	if e = f.Truncate(1 << 32); e != nil {
		f.Close()
		t.Fatal(e)
	}
	f.Close()
	_, e = b.GetLimited(context.Background(), SHA256Hex([]byte("sparse")), 1024)
	errKind(t, e, core.PayloadTooLarge)
}
func TestBlobSourceSameLengthTrustAndOwnedWaitCancellation(t *testing.T) {
	b := NewBlobStore(t.TempDir())
	sha := mustPut(t, b, []byte("hello"))
	if e := os.WriteFile(filepath.Join(b.Root(), sha), []byte("other"), 0600); e != nil {
		t.Fatal(e)
	}
	eq(t, mustPut(t, b, []byte("hello")), sha)
	eq(t, blobGet(t, b, sha), []byte("other"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e := b.ReferenceGuard(ctx)
	eq(t, errors.Is(e, context.Canceled), true)
	first, e := b.ReferenceGuard(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	gcctx, gccancel := context.WithCancel(context.Background())
	pending := make(chan error, 1)
	go func() {
		lease, e := b.GCGuard(gcctx)
		if lease != nil {
			lease.Release()
		}
		pending <- e
	}()
	gccancel()
	select {
	case e = <-pending:
		eq(t, errors.Is(e, context.Canceled), true)
	case <-time.After(time.Second):
		first.Release()
		t.Fatal("cancelled guard did not join")
	}
	first.Release()
	first.Release()
	gc, e := b.GCGuard(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	gc.Release()
}
