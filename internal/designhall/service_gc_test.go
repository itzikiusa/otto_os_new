package designhall

import (
	"context"
	"database/sql"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestServiceBlobReferenceFenceSpansActualSQLPublication(t *testing.T) {
	s, _ := privateService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r := createContent(t, s, "html", "Fence", []byte("first"))
	body := []byte("published while collector waits")
	sha := SHA256Hex(body)
	held, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	var wg sync.WaitGroup
	defer func() { unblock(); cancel(); wg.Wait() }()
	dbErr := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		dbErr <- s.Store().Pool().WithWrite(ctx, func(*sql.Tx) error {
			close(held)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-held:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	pin, e := s.Blobs().ReferenceGuard(ctx)
	if e != nil {
		t.Fatal(e)
	}
	f := pin.fence
	defer pin.Release()
	save := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, e := s.CommitBytes(ctx, r.Artifact, body, saveOptions(nil, UserAuthor("u1")))
		save <- e
	}()
	for {
		f.mu.Lock()
		readers := f.readers
		f.mu.Unlock()
		if readers > 1 && s.Blobs().Exists(ctx, sha) {
			break
		}
		select {
		case e := <-save:
			t.Fatalf("save ended before SQL release: %v", e)
		case <-ctx.Done():
			t.Fatal("save did not pin actual blob")
		default:
			runtime.Gosched()
		}
	}
	pin.Release()
	gc := make(chan *BlobGuard, 1)
	gcErr := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		g, e := s.Blobs().GCGuard(ctx)
		if e != nil {
			gcErr <- e
		} else {
			gc <- g
		}
	}()
	for {
		f.mu.Lock()
		queued := len(f.queue) > 0
		f.mu.Unlock()
		if queued {
			break
		}
		select {
		case g := <-gc:
			g.Release()
			t.Fatal("GC passed active publication reference")
		case e := <-gcErr:
			t.Fatal(e)
		case <-ctx.Done():
			t.Fatal("GC never queued")
		default:
			runtime.Gosched()
		}
	}
	var count int
	if e := s.Store().Pool().Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM design_versions WHERE artifact_id=?`, r.Artifact.ID).Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
	unblock()
	if e := <-dbErr; e != nil {
		t.Fatal(e)
	}
	var g *BlobGuard
	select {
	case g = <-gc:
	case e := <-gcErr:
		t.Fatal(e)
	case <-ctx.Done():
		t.Fatal("GC not released after actual commit")
	}
	defer g.Release()
	used, e := s.Store().BlobInUse(ctx, sha)
	if e != nil || !used {
		t.Fatal("GC observed blob unreferenced after publication", used, e)
	}
	g.Release()
	select {
	case e := <-save:
		if e != nil {
			t.Fatal(e)
		}
	case <-ctx.Done():
		t.Fatal("save did not join")
	}
}
