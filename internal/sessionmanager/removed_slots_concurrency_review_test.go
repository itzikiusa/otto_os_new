//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"sync"
	"testing"
	"time"
)

func TestRemovedSlotConcurrentExplicitOwnersReleaseTheirOriginalState(t *testing.T) {
	m, ws := removedSlotFixture(t)
	row := shell(t, m, ws, "printf ready; while IFS= read -r line; do :; done")
	eventually(t, "initial real status write not committed", func() bool {
		current, err := m.repo.Get(context.Background(), row.ID)
		return err == nil && current.Status == sessionmodel.Working
	})
	release := removedSlotBlockWriter(t, m)
	removed := make(chan error, 1)
	go func() { removed <- m.Remove(context.Background(), row.ID) }()
	eventually(t, "Remove did not reach its writer wait", func() bool { return m.LiveHandle(row.ID) == nil })
	var owners sync.WaitGroup
	start := make(chan struct{})
	for range 8 {
		owners.Add(1)
		go func() {
			defer owners.Done()
			<-start
			for range 32 {
				attach := m.Attach(row.ID)
				grid := m.GridWatch(row.ID)
				eviction := m.EvictSignal(row.ID)
				turn := m.HoldForTurn(row.ID)
				m.PublishGrid(row.ID)
				attach.Close()
				grid.Close()
				eviction.Close()
				turn.Close()
			}
		}()
	}
	close(start)
	release()
	var err error
	select {
	case err = <-removed:
	case <-time.After(10 * time.Second):
		t.Fatal("Remove did not join after writer release")
	}
	ownersDone := make(chan struct{})
	go func() { owners.Wait(); close(ownersDone) }()
	select {
	case <-ownersDone:
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent explicit owners failed to join")
	}
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	retained := m.sessions[row.ID] != nil
	m.mu.Unlock()
	if retained {
		t.Fatal("concurrent explicit owners left an orphaned removed-ID registry root")
	}
}

func TestRemovedSlotCheckedAdmissionPropagatesReadFailureWithoutInventedOwnership(t *testing.T) {
	m, ws := removedSlotFixture(t)
	row, err := m.repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Connection, Provider: "private-no-process", Title: "private cold admission", CWD: ws.RootPath, CreatedBy: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.repo.Pool().Reader.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = m.Restart(context.Background(), row.ID, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "exit 0"}, CWD: &ws.RootPath})
	if err == nil {
		t.Fatal("cold admission hid the real database read failure")
	}
	var typed core.Error
	if errors.As(err, &typed) && typed.Kind == core.NotFound {
		t.Fatalf("database failure fabricated missing-row authority: %v", err)
	}
	m.mu.Lock()
	retained := m.sessions[row.ID] != nil
	m.mu.Unlock()
	if retained || m.LiveHandle(row.ID) != nil {
		t.Fatal("failed cold admission published fake runtime ownership")
	}
}
