package mcprepo

import (
	"otto/internal/mcp"
	"sync/atomic"
	"testing"
	"time"
)

// Scoped routing is a Go host-lifetime adaptation: independently owned app
// stores share a process in tests without sharing a closed first app's bus.
func TestApprovalScopesActualStoresIsolateAndRebind(t *testing.T) {
	a, b := fixture(t), fixture(t)
	var aCalls, bCalls, rebound atomic.Int32
	stopA, err := RegisterApprovalChangeScope(a, func(mcp.ApprovalChange) { aCalls.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	defer stopA()
	stopB, err := RegisterApprovalChangeScope(b, func(mcp.ApprovalChange) { bCalls.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	defer stopB()
	createApproval(t, NewApprovals(a), "agent")
	if aCalls.Load() != 1 || bCalls.Load() != 0 {
		t.Fatal("app A reached another store hook")
	}
	stopA()
	createApproval(t, NewApprovals(b), "agent")
	if aCalls.Load() != 1 || bCalls.Load() != 1 {
		t.Fatal("closed app retained approval routing")
	}
	stopNew, err := RegisterApprovalChangeScope(a, func(mcp.ApprovalChange) { rebound.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	defer stopNew()
	createApproval(t, NewApprovals(a), "agent")
	if rebound.Load() != 1 || aCalls.Load() != 1 {
		t.Fatal("new app could not bind previously closed scope")
	}
	if extra, err := RegisterApprovalChangeScope(a, func(mcp.ApprovalChange) { t.Error("active owner replaced") }); err == nil {
		extra()
		t.Fatal("active duplicate scope replaced first owner")
	}
}
func TestApprovalScopeRevocationFencesAndJoinsCallback(t *testing.T) {
	store := fixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	stop, err := RegisterApprovalChangeScope(store, func(mcp.ApprovalChange) { calls.Add(1); close(entered); <-release })
	if err != nil {
		t.Fatal(err)
	}
	created := make(chan struct{})
	go func() { defer close(created); createApproval(t, NewApprovals(store), "agent") }()
	<-entered
	revoked := make(chan struct{})
	go func() { stop(); close(revoked) }()
	select {
	case <-revoked:
		t.Fatal("revoke returned with callback still using its owner")
	case <-time.After(25 * time.Millisecond):
	}
	close(release)
	select {
	case <-revoked:
	case <-time.After(time.Second):
		t.Fatal("revoke did not join callback")
	}
	<-created
	createApproval(t, NewApprovals(store), "agent")
	stop()
	if calls.Load() != 1 {
		t.Fatal("callback ran after revoke fence")
	}
}
func TestApprovalClosedScopeNeverFallsBackToLegacyGlobalHook(t *testing.T) {
	// Instrument only this test's legacy fallback, restoring its exact previous
	// pointer afterwards. Production boot never resets FIRST_WINS or global state.
	var fallback atomic.Int32
	hook := func(mcp.ApprovalChange) { fallback.Add(1) }
	old := approvalHook.Swap(&hook)
	defer approvalHook.Store(old)
	scoped := fixture(t)
	stop, err := RegisterApprovalChangeScope(scoped, func(mcp.ApprovalChange) {})
	if err != nil {
		t.Fatal(err)
	}
	stop()
	createApproval(t, NewApprovals(scoped), "agent")
	if fallback.Load() != 0 {
		t.Fatal("revoked scope fell back to stale global bus hook")
	}
	unscoped := fixture(t)
	createApproval(t, NewApprovals(unscoped), "agent")
	if fallback.Load() != 1 {
		t.Fatal("unscoped source global behavior changed")
	}
	if stop, err := RegisterApprovalChangeScope(nil, hook); err == nil {
		stop()
		t.Fatal("nil store accepted")
	}
	if stop, err := RegisterApprovalChangeScope(scoped, nil); err == nil {
		stop()
		t.Fatal("nil hook accepted")
	}
}
