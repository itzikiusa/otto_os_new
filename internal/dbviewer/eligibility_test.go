package dbviewer

import (
	"context"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

func TestResolvedScopeRechecksCredentialGenerationAndPolicyRevision(t *testing.T) {
	s, backend, c, _ := resolutionFixture(t)
	ctx := context.Background()
	p := policyFor(c.ID, "bob", []string{"discover", "db_query", "db_data"}, nil)
	p = storePolicy(t, s.pool, p)
	r := mustValue(s.resolve(ctx, c.ID, "bob", nil, "db_query", false))
	defer r.release()
	snap := mustValue(s.accessSnapshot(ctx, c.ID))
	mustOK(t, s.checkResolvedScopeSnapshot(ctx, snap, "bob", nil, "db_query", r))
	backend.value = "longer fixture credential generation"
	assertErrorKind(t, s.checkResolvedScopeSnapshot(ctx, snap, "bob", nil, "db_query", r), core.Forbidden, "authorization or credentials changed")
	backend.value = "fixture-password"
	p = storePolicy(t, s.pool, p)
	snap.policy = p
	assertErrorKind(t, s.checkResolvedScopeSnapshot(ctx, snap, "bob", nil, "db_query", r), core.Forbidden, "authorization or credentials changed")
}
func TestQueryEligibilityPreservesLegacyTickAndModeSwitchSemantics(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	ctx := context.Background()
	r := mustValue(s.resolve(ctx, c.ID, "alice", nil, "db_query", false))
	defer r.release()
	snap := mustValue(s.accessSnapshot(ctx, c.ID))
	req := model.QueryRequest{Statement: "GET fixture"}
	// Source Legacy ticks intentionally only fence scope-mode changes, leaving
	// route admission separate rather than adding new midquery account checks.
	_, e := s.pool.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='alice'`)
	mustOK(t, e)
	mustOK(t, s.queryEligibleSnapshot(ctx, snap, "alice", req, r))
	snap.policy = storePolicy(t, s.pool, policyFor(c.ID, "bob", []string{"discover", "db_query", "db_data"}, nil))
	assertErrorKind(t, s.queryEligibleSnapshot(ctx, snap, "bob", req, r), core.Forbidden, "authorization or credentials changed")
	_, e = s.pool.Writer.Exec(`UPDATE users SET disabled=0 WHERE id='alice'`)
	mustOK(t, e)
	governed := mustValue(s.resolve(ctx, c.ID, "bob", nil, "db_query", false))
	defer governed.release()
	snap.policy = access.LegacyPolicy(access.Connection, c.ID)
	assertErrorKind(t, s.queryEligibleSnapshot(ctx, snap, "bob", req, governed), core.Forbidden, "authorization or credentials changed")
}

func TestProductionSnapshotReuseExpiresAfterFiftyMillisecondsBeforeNativeIO(t *testing.T) {
	s, id, peer := queryFixture(t, false)
	ctx := context.Background()
	snap := mustValue(s.accessSnapshot(ctx, id))
	r := mustValue(s.resolveSnapshot(ctx, snap, "alice", nil, "db_query", false))
	_ = storePolicy(t, s.pool, policyFor(id, "alice", []string{"discover", "db_query", "db_data"}, nil))
	_, e := s.executeRecorded(ctx, r, id, "alice", model.QueryRequest{Statement: "GET fixture"}, &model.CancelToken{}, true, preExecution{snapshot: snap, at: time.Now().Add(-100 * time.Millisecond)})
	assertErrorKind(t, e, core.Forbidden, "authorization or credentials changed")
	peer.mu.Lock()
	defer peer.mu.Unlock()
	for _, command := range peer.commands {
		if command[0] == "GET" {
			t.Fatal("expired pre-execution authorization snapshot reached native driver")
		}
	}
}
