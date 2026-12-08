package dbviewer

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

func TestWriteGuardConfirmationIsPersonOnlyAndExplainNeverBypasses(t *testing.T) {
	ctx := context.Background()
	human := auth.WithRequestCredential(ctx, auth.RequestCredential{})
	agent := auth.WithRequestCredential(ctx, auth.RequestCredential{Agent: true})
	c := connectionsrepo.Connection{Name: "fixture", Kind: connectionsrepo.Redis, Environment: connectionsrepo.Prod, ReadOnly: true}
	request := model.QueryRequest{Statement: "SET fixture value", Explain: true}
	for _, origin := range []context.Context{ctx, agent} {
		assertErrorKind(t, guardWrite(origin, nil, c, request), core.Conflict, "an agent cannot write")
	}
	assertErrorKind(t, guardWrite(human, nil, c, request), core.Conflict, "confirm the write")
	request.ConfirmWrite = true
	mustOK(t, guardWrite(human, nil, c, request))
	assertErrorKind(t, guardWrite(agent, nil, c, request), core.Forbidden, "an agent session's credential cannot confirm")
	request.Statement = "GET fixture"
	request.ConfirmWrite = false
	mustOK(t, guardWrite(agent, nil, c, request))
	request.Statement = "KEYS *"
	assertErrorKind(t, guardWrite(agent, nil, c, request), core.Conflict, "use SCAN with MATCH/COUNT instead")
	assertErrorKind(t, guardWrite(human, nil, c, request), core.Conflict, "or confirm to run it")
	c.Environment = connectionsrepo.Dev
	c.ReadOnly = false
	request.Statement = "SET fixture value"
	mustOK(t, guardWrite(agent, nil, c, request))
}
func TestReadOnlyGatesAndMCPLimitsHaveDistinctMarkers(t *testing.T) {
	ctx := context.Background()
	assertErrorKind(t, EnsureReadOnly(ctx, nil, model.Redis, "SET fixture value"), core.Forbidden, "mcp_read_only: only read-only statements")
	assertErrorKind(t, EnsureReadOnlyRequest(ctx, nil, model.Redis, "SET fixture value"), core.Forbidden, "read_only: this run was requested read-only")
	assertErrorKind(t, EnsureExportReadOnly(ctx, nil, model.Redis, "SET fixture value"), core.Forbidden, "read_only: an export re-runs the statement")
	assertErrorKind(t, EnsureReadOnly(ctx, nil, model.Redis, "KEYS *"), core.Forbidden, "KEYS blocks the Redis server")
	assertErrorKind(t, EnsureReadOnly(ctx, nil, model.Redis, " \n"), core.Invalid, "empty statement")
	mustOK(t, EnsureReadOnly(ctx, nil, model.Redis, "SCAN 0 MATCH fixture:* COUNT 10"))
	for _, tc := range []struct {
		requested *uint64
		want      uint64
	}{{nil, 15000}, {testPtr(uint64(0)), 15000}, {testPtr(uint64(1)), 1}, {testPtr(uint64(20000)), 15000}} {
		if got := MCPQueryTimeoutMS(tc.requested); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
}
func TestEnforcedExecutionSeparatesNativeUnparsedEditorTrustAndImmutableProdApproval(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	ctx := context.Background()
	p := storePolicy(t, s.pool, policyFor(c.ID, "bob", []string{"discover", "db_query"}, nil))
	snap := accessSnapshot{connection: c, policy: p}
	req := model.QueryRequest{Statement: "GET fixture"}
	assertErrorKind(t, s.executionAccessSnapshot(ctx, snap, "bob", req), core.Forbidden, "no_matching_allow")
	p.Rules[0].Operations = append(p.Rules[0].Operations, "db_data", "db_schema")
	snap.policy = storePolicy(t, s.pool, p)
	mustOK(t, s.executionAccessSnapshot(ctx, snap, "bob", req))
	req.Statement = "SET fixture value"
	req.ConfirmWrite = true
	snap.connection.ReadOnly = true
	assertErrorKind(t, s.executionAccessSnapshot(ctx, snap, "bob", req), core.Forbidden, "read-only connection")
	snap.connection.ReadOnly = false
	snap.connection.Environment = connectionsrepo.Prod
	assertErrorKind(t, s.executionAccessSnapshot(ctx, snap, "bob", req), core.Forbidden, "review_required:")
	snap.connection.Environment = connectionsrepo.Dev
	mustOK(t, s.executionAccessSnapshot(ctx, snap, "bob", req))
}
func TestMaskResultIncludesEveryNestedResultSet(t *testing.T) {
	result := model.EmptyResult()
	result.Rows = [][]any{{map[string]any{"password": "fixture-private", "email": "fixture@example.com"}}}
	nested := model.EmptyResult()
	nested.Rows = [][]any{{"nested@example.com"}}
	result.MoreResults = []model.QueryResult{nested}
	maskResult(&result)
	raw := mustValue(json.Marshal(result))
	if !result.Masked || !result.MoreResults[0].Masked || strings.Contains(string(raw), "fixture-private") || strings.Contains(string(raw), "nested@example.com") {
		t.Fatal("nested cells leaked or mask marker missing", string(raw))
	}
}
