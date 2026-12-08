package memory

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func TestSourceMemoryAccessSingleStatementWorkspaceAndDedup(t *testing.T) {
	s, _ := memoryFixture(t)
	ctx := context.Background()
	in := DefaultNewMemory()
	in.Scope = Workspace
	in.Body = "alpha fact"
	a, err := s.Save(ctx, "ws", "u", []NewMemory{in})
	if err != nil {
		t.Fatal(err)
	}
	in.Body = "beta fact"
	b, err := s.Save(ctx, "ws", "u", []NewMemory{in})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.bumpAccess(ctx, "ws", []string{a[0].ID, b[0].ID, a[0].ID, "missing"}); err != nil {
		t.Fatal(err)
	}
	if err := s.bumpAccess(ctx, "other", []string{a[0].ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.bumpAccess(ctx, "ws", nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a[0].ID, b[0].ID} {
		m, err := s.Get(ctx, "ws", id)
		if err != nil || m.AccessCount != 1 || m.LastAccessedAt == nil {
			t.Fatal(m, err)
		}
	}
}

func TestMemorySearchDoesNotWaitForWriterAndCloseJoinsOwnAccess(t *testing.T) {
	s, db := memoryFixture(t)
	ctx := context.Background()
	in := DefaultNewMemory()
	in.Scope = Workspace
	in.Body = "nonblocking writer"
	if _, err := s.Save(ctx, "ws", "u", []NewMemory{in}); err != nil {
		t.Fatal(err)
	}
	locked := make(chan struct{})
	release := make(chan struct{})
	writerDone := make(chan error, 1)
	go func() { writerDone <- db.WithWrite(ctx, func(*sql.Tx) error { close(locked); <-release; return nil }) }()
	<-locked
	// Always release even if a regression fails the bounded assertions.
	defer func() {
		close(release)
		if err := <-writerDone; err != nil {
			t.Error(err)
		}
	}()
	done := make(chan error, 1)
	go func() { _, err := s.Search(ctx, "ws", MemoryQuery{}); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Search waited on accounting write")
	}
	for range 300 {
		s.enqueueAccess("ws", []string{"missing"})
	}
	s.accessMu.Lock()
	pending := len(s.accessQueue)
	capacity := cap(s.accessQueue)
	s.accessMu.Unlock()
	if pending > 128 || capacity != 128 {
		t.Fatal("unbounded pending access work", pending, capacity)
	}
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close did not cancel/join writer before borrowed Store")
	}
	s.Close()
	s.enqueueAccess("ws", []string{"after-close"})
}
