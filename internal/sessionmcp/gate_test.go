package sessionmcp

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestActivationGateWriterWaitsForWholeLaunchAndBlocksLaterReaders(t *testing.T) {
	g := NewGate()
	r, e := g.Read(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	writer := make(chan *Lease, 1)
	go func() {
		v, e := g.Write(context.Background())
		if e != nil {
			t.Error(e)
		}
		writer <- v
	}()
	deadline := time.Now().Add(time.Second)
	for g.waitingWriters() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("writer not queued")
		}
		time.Sleep(time.Millisecond)
	}
	reader := make(chan *Lease, 1)
	go func() {
		v, e := g.Read(context.Background())
		if e != nil {
			t.Error(e)
		}
		reader <- v
	}()
	select {
	case <-writer:
		t.Fatal("writer crossed live launch")
	case <-reader:
		t.Fatal("reader crossed queued activation writer")
	case <-time.After(10 * time.Millisecond):
	}
	r.Release()
	r.Release()
	var w *Lease
	select {
	case w = <-writer:
	case <-time.After(time.Second):
		t.Fatal("writer starved")
	}
	select {
	case <-reader:
		t.Fatal("reader crossed activation mutation")
	case <-time.After(10 * time.Millisecond):
	}
	w.Release()
	select {
	case v := <-reader:
		v.Release()
	case <-time.After(time.Second):
		t.Fatal("reader remained blocked")
	}
}
func TestActivationGateCanceledWaitersDoNotLeakOrBlockFollowingLaunch(t *testing.T) {
	g := NewGate()
	held, e := g.Write(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = g.Read(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = g.Write(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	held.Release()
	r, e := g.Read(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	r.Release()
	if ActivationGate() != ActivationGate() {
		t.Fatal("activation gate is not process-wide")
	}
}

func TestActivationGateCancellationAfterEnqueue(t *testing.T) {
	g := NewGate()
	held, e := g.Read(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		lease, e := g.Write(ctx)
		if lease != nil {
			lease.Release()
		}
		result <- e
	}()
	deadline := time.Now().Add(time.Second)
	for g.waitingWriters() == 0 {
		if time.Now().After(deadline) {
			held.Release()
			t.Fatal("writer not queued")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if e := <-result; !errors.Is(e, context.Canceled) {
		held.Release()
		t.Fatal(e)
	}
	if g.waitingWriters() != 0 {
		held.Release()
		t.Fatal("canceled writer leaked")
	}
	held.Release()
	writer, e := g.Write(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	writer.Release()
}
