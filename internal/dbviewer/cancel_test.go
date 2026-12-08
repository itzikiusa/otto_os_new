package dbviewer

import (
	"context"
	"testing"

	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

func TestLegacyCancelUsesOwnerAndAbortOutcomeWithoutInventingNativeStop(t *testing.T) {
	s, id, peer := queryFixture(t, true)
	done := make(chan error, 1)
	go func() {
		_, e := s.Run(context.Background(), id, "alice", model.QueryRequest{Statement: "GET fixture", QueryID: testPtr("q")})
		done <- e
	}()
	awaitQuerySignal(t, peer.entered)
	wrong := mustValue(s.Cancel(context.Background(), id, "bob", "q"))
	if wrong.Status != CancelNotRunning {
		t.Fatal("another user canceled owner query", wrong)
	}
	stopped := mustValue(s.Cancel(context.Background(), id, "alice", "q"))
	if stopped.Status != CancelAborted {
		t.Fatal("Redis command abort mislabeled native cancel", stopped)
	}
	assertErrorKind(t, awaitQueryError(t, done), core.Conflict, "query was stopped before it returned a result")
	waitQueryStatus(t, s, id, "alice", "q", "unknown")
	if h := mustValue(s.repository.ListHistory(context.Background(), id, 100)); len(h) != 0 {
		t.Fatal("aborted task recorded history", len(h))
	}
	peer.unblock()
}
func TestDuplicateQueryIDConflictsAndDeliveredOutcomeIsNotRetained(t *testing.T) {
	s, id, peer := queryFixture(t, true)
	done := make(chan error, 1)
	go func() {
		_, e := s.Run(context.Background(), id, "alice", model.QueryRequest{Statement: "GET fixture", QueryID: testPtr("same")})
		done <- e
	}()
	awaitQuerySignal(t, peer.entered)
	_, e := s.Run(context.Background(), id, "alice", model.QueryRequest{Statement: "GET fixture", QueryID: testPtr("same")})
	assertErrorKind(t, e, core.Conflict, "query id is already running")
	peer.unblock()
	mustOK(t, awaitQueryError(t, done))
	waitQueryStatus(t, s, id, "alice", "same", "unknown")
	if h := mustValue(s.repository.ListHistory(context.Background(), id, 100)); len(h) != 1 {
		t.Fatal("duplicate or delivered count", len(h))
	}
}
func TestCloseConnectionCancelsCapturedQueryAndReopensFreshGeneration(t *testing.T) {
	s, id, peer := queryFixture(t, true)
	done := make(chan error, 1)
	go func() {
		_, e := s.Run(context.Background(), id, "alice", model.QueryRequest{Statement: "GET fixture", QueryID: testPtr("close")})
		done <- e
	}()
	awaitQuerySignal(t, peer.entered)
	mustOK(t, s.CloseConnection(context.Background(), id))
	assertErrorKind(t, awaitQueryError(t, done), core.Conflict, "Connection closed")
	peer.unblock()
	_ = mustValue(s.Run(context.Background(), id, "alice", model.QueryRequest{Statement: "GET fixture"}))
	if h := mustValue(s.repository.ListHistory(context.Background(), id, 100)); len(h) != 2 || !h[0].OK {
		t.Fatal("close/reopen history", h)
	}
}
func TestGovernedCloseForUserKeepsOtherUsersAndConnectionGeneration(t *testing.T) {
	s, _, c, driver := resolutionFixture(t)
	p := policyFor(c.ID, "alice", []string{"discover", "db_query", "db_data"}, nil)
	other := p.Rules[0]
	other.ID = "other"
	other.SubjectID = "bob"
	p.Rules = append(p.Rules, other)
	_ = storePolicy(t, s.pool, p)
	a := mustValue(s.resolve(context.Background(), c.ID, "alice", nil, "db_query", false))
	defer a.release()
	b := mustValue(s.resolve(context.Background(), c.ID, "bob", nil, "db_query", false))
	defer b.release()
	mustOK(t, s.CloseForUser(context.Background(), c.ID, "bob"))
	mustOK(t, a.config.Check())
	mustOK(t, b.config.Check())
	driver.mu.Lock()
	closed := append([]string{}, (*driver.closed)...)
	driver.mu.Unlock()
	if len(closed) != 1 || closed[0] != b.config.CacheKey() {
		t.Fatal("governed close crossed caller keys", closed)
	}
	s.lifecycles.mu.Lock()
	_, alicePresent := s.active[c.ID+"\x00alice\x00db_query\x00"]
	_, bobPresent := s.active[c.ID+"\x00bob\x00db_query\x00"]
	s.lifecycles.mu.Unlock()
	if !alicePresent || bobPresent {
		t.Fatal("caller-owned close registry")
	}
}
