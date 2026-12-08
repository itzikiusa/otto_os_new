package sftpruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testPool(t *testing.T) *Pool {
	t.Helper()
	p := NewPool(PoolOptions{Session: Options{TempDir: t.TempDir(), Runner: &fakeRunner{}}})
	t.Cleanup(func() {
		if e := p.Close(context.Background()); e != nil {
			t.Fatal(e)
		}
	})
	return p
}
func TestPoolSourceActorProfileReuseAndLeaseIdle(t *testing.T) {
	p := testPool(t)
	a, e := p.Acquire("alice", "conn", Params{Host: "h"})
	if e != nil {
		t.Fatal(e)
	}
	a2, _ := p.Acquire("alice", "conn", Params{Host: "h"})
	if a.Session != a2.Session {
		t.Fatal("not reused")
	}
	a2.Release()
	b, _ := p.Acquire("bob", "conn", Params{Host: "h"})
	port := uint16(2222)
	c, _ := p.Acquire("alice", "conn", Params{Host: "h", Port: &port})
	if a.Session == b.Session || a.Session == c.Session {
		t.Fatal("scope collision")
	}
	p.mu.Lock()
	for _, entry := range p.entries {
		entry.touched = time.Now().Add(-61 * time.Second)
	}
	p.mu.Unlock()
	p.Prune()
	if p.Len() != 3 {
		t.Fatal("pruned leased", p.Len())
	}
	a.Release()
	a.Release()
	b.Release()
	c.Release()
	p.Prune()
	if p.Len() != 0 {
		t.Fatal("retained idle", p.Len())
	}
}
func TestPoolSourceCapacityAndUnleasedEviction(t *testing.T) {
	p := testPool(t)
	leases := []*Lease{}
	for i := 0; i < 32; i++ {
		v, e := p.Acquire("a", fmt.Sprint(i), Params{Host: "h"})
		if e != nil {
			t.Fatal(e)
		}
		leases = append(leases, v)
	}
	if _, e := p.Acquire("a", "overflow", Params{Host: "h"}); e == nil || e.Error() != "conflict: all SFTP sessions are busy; retry after a transfer finishes" {
		t.Fatal(e)
	}
	leases[0].Release()
	v, e := p.Acquire("a", "overflow", Params{Host: "h"})
	if e != nil {
		t.Fatal(e)
	}
	v.Release()
	for _, l := range leases {
		l.Release()
	}
	if p.Len() != 32 {
		t.Fatal(p.Len())
	}
}
func TestPoolCloseFencesAndJoins(t *testing.T) {
	var n atomic.Int64
	p := NewPool(PoolOptions{Session: Options{TempDir: t.TempDir(), Runner: &fakeRunner{}}, Factory: func(o Options) (*Session, error) { n.Add(1); return NewSession(o) }})
	v, e := p.Acquire("a", "c", Params{Host: "h"})
	if e != nil {
		t.Fatal(e)
	}
	if e = p.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	v.Release()
	if _, e = p.Acquire("a", "c", Params{Host: "h"}); e == nil {
		t.Fatal("admitted after close")
	}
	if n.Load() != 1 {
		t.Fatal(n.Load())
	}
}

func TestPoolCloseJoinsRetiredTransportCleanup(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	f := &fakeRunner{fn: func(ctx context.Context, c Command) (Output, error) {
		if c.Program == "ssh" {
			once.Do(func() { close(entered) })
			<-release
		}
		return Output{}, nil
	}}
	p := NewPool(PoolOptions{Session: Options{TempDir: t.TempDir(), Runner: f}})
	a, e := p.Acquire("a", "old", Params{Host: "h"})
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(a.Session.controlPath, nil, 0600); e != nil {
		t.Fatal(e)
	}
	a.Release()
	p.mu.Lock()
	for _, v := range p.entries {
		v.touched = time.Now().Add(-61 * time.Second)
	}
	p.mu.Unlock()
	acquired := make(chan *Lease, 1)
	go func() { v, _ := p.Acquire("a", "new", Params{Host: "h"}); acquired <- v }()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	e = p.Close(ctx)
	cancel()
	close(release)
	v := <-acquired
	if v != nil {
		v.Release()
	}
	p.Close(context.Background())
	if !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("Close returned before retired transport cleanup joined", e)
	}
}
