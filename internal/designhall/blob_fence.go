package designhall

import (
	"context"
	"os"
	"sync"

	"otto/internal/fsidentity"
)

// The root registry retains only active owners/waiters, matching source weak
// lock ownership. Acquisition is FIFO: a waiting GC writer fences later reads.
var blobFences = struct {
	sync.Mutex
	roots map[string]*blobFence
}{roots: map[string]*blobFence{}}

type blobFence struct {
	key     string
	refs    int
	mu      sync.Mutex
	readers int
	writer  bool
	queue   []*blobWaiter
}
type blobWaiter struct {
	write, granted bool
	ready          chan struct{}
}
type BlobGuard struct {
	once  sync.Once
	fence *blobFence
	write bool
}

func (b *BlobStore) ReferenceGuard(ctx context.Context) (*BlobGuard, error) {
	return b.acquireGuard(ctx, false)
}
func (b *BlobStore) GCGuard(ctx context.Context) (*BlobGuard, error) {
	return b.acquireGuard(ctx, true)
}
func (b *BlobStore) acquireGuard(ctx context.Context, write bool) (*BlobGuard, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if e := os.MkdirAll(b.root, 0777); e != nil {
		return nil, blobError("create blob dir", e)
	}
	key, e := fsidentity.Canonical(b.root)
	if e != nil {
		return nil, blobError("blob root identity", e)
	}
	blobFences.Lock()
	f := blobFences.roots[key]
	if f == nil {
		f = &blobFence{key: key}
		blobFences.roots[key] = f
	}
	f.refs++
	blobFences.Unlock()
	w := &blobWaiter{write: write, ready: make(chan struct{})}
	f.mu.Lock()
	f.queue = append(f.queue, w)
	f.pump()
	f.mu.Unlock()
	select {
	case <-w.ready:
		return &BlobGuard{fence: f, write: write}, nil
	case <-ctx.Done():
		f.mu.Lock()
		if w.granted {
			if write {
				f.writer = false
			} else {
				f.readers--
			}
		} else {
			for i, item := range f.queue {
				if item == w {
					copy(f.queue[i:], f.queue[i+1:])
					f.queue[len(f.queue)-1] = nil
					f.queue = f.queue[:len(f.queue)-1]
					break
				}
			}
		}
		f.pump()
		f.mu.Unlock()
		f.dropRef()
		return nil, ctx.Err()
	}
}
func (f *blobFence) pump() {
	if f.writer {
		return
	}
	for len(f.queue) > 0 {
		w := f.queue[0]
		if w.write {
			if f.readers > 0 {
				return
			}
			f.writer = true
		} else {
			f.readers++
		}
		f.queue[0] = nil
		f.queue = f.queue[1:]
		w.granted = true
		close(w.ready)
		if w.write {
			return
		}
	}
}
func (f *blobFence) dropRef() {
	blobFences.Lock()
	f.refs--
	if f.refs == 0 && blobFences.roots[f.key] == f {
		delete(blobFences.roots, f.key)
	}
	blobFences.Unlock()
}
func (g *BlobGuard) Release() {
	if g == nil {
		return
	}
	g.once.Do(func() {
		f := g.fence
		f.mu.Lock()
		if g.write {
			f.writer = false
		} else {
			f.readers--
		}
		f.pump()
		f.mu.Unlock()
		f.dropRef()
	})
}
