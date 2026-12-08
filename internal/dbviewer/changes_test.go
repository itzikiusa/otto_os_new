package dbviewer

import (
	"context"
	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReviewedFingerprintIncludesActualSecretAndExactNode(t *testing.T) {
	s, backend, c, _ := resolutionFixture(t)
	ctx := context.Background()
	first := mustValue(s.ChangeTargetFingerprint(ctx, c.ID, "alice", testPtr("db:app")))
	backend.value = "fixture-passwore" // equal byte length, unlike generic pool key.
	second := mustValue(s.ChangeTargetFingerprint(ctx, c.ID, "alice", testPtr("db:app")))
	third := mustValue(s.ChangeTargetFingerprint(ctx, c.ID, "alice", testPtr("app")))
	if first == second || second == third || len(first) != 64 {
		t.Fatal("approval fingerprint omitted a binding")
	}
	if strings.Contains(first, "fixture") {
		t.Fatal("secret material exposed")
	}
}
func TestReviewedExecutionRequiresPersistedClaimEvenRoot(t *testing.T) {
	s, _, _, _ := resolutionFixture(t)
	_, e := s.ExecuteApprovedChange(context.Background(), "missing", "missing", "root")
	assertErrorKind(t, e, core.Forbidden, "not claimed by this executor")
}
func TestApprovedPreflightRejectsUnsupportedAndReadOnlyBeforeNativeIO(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	ctx := context.Background()
	e := s.PreflightApprovedChange(ctx, c.ID, "root", nil, "DELETE FROM t")
	assertErrorKind(t, e, core.Forbidden, "MySQL and PostgreSQL only")
	_, e = s.pool.Writer.Exec(`UPDATE connections SET kind='postgres',read_only=1 WHERE id=?`, c.ID)
	mustOK(t, e)
	e = s.PreflightApprovedChange(ctx, c.ID, "root", nil, "DELETE FROM t")
	assertErrorKind(t, e, core.Forbidden, "read-only connection")
}

func TestReviewFingerprintJSONMatchesSerdeNumberAndStringShape(t *testing.T) {
	value := mustValue(decodeFingerprintParams([]byte(`{"z":-0.0,"a":"<tag>\u2028\\u2028","n":9007199254740993,"dup":0,"dup":1}`)))
	var out strings.Builder
	mustOK(t, appendFingerprintJSON(&out, value))
	if got, want := out.String(), "{\"a\":\"<tag>\u2028\\\\u2028\",\"dup\":1,\"n\":9007199254740993,\"z\":-0.0}"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
func claimedChangeFixture(t *testing.T, user string) (*Service, string, *importSQLBoundary) {
	t.Helper()
	s, _, c, base := resolutionFixture(t)
	ctx := context.Background()
	base.engine = model.Postgres
	s.parser = loadSourceParser(t)
	driver := &importSQLBoundary{resolutionDriver: base}
	s.registry.drivers[model.Postgres] = driver
	_, e := s.pool.Writer.Exec(`UPDATE connections SET kind='postgres' WHERE id=?`, c.ID)
	mustOK(t, e)
	snap := mustValue(s.accessSnapshot(ctx, c.ID))
	fingerprint := mustValue(s.ChangeTargetFingerprint(ctx, c.ID, user, testPtr("app")))
	_, e = s.pool.Writer.Exec(`INSERT INTO database_changes(id,author_id,real_author_id,title,script,targets_json,status,content_hash,executor_id,approval_hash,created_at,updated_at)VALUES('change',?,?,'fixture','SELECT 1','[]','running','immutable-fixture',?,'immutable-fixture','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, user, user, user)
	mustOK(t, e)
	_, e = s.pool.Writer.Exec(`INSERT INTO database_change_attempts(id,change_id,connection_id,node,script,state,executor_id,content_hash,policy_revision,connection_fingerprint,ordinal)VALUES('attempt','change',?,'app','SELECT 1','running',?,'immutable-fixture',?,?,0)`, c.ID, user, snap.policy.Revision, fingerprint)
	mustOK(t, e)
	return s, c.ID, driver
}
func TestReviewedClaimBindsArtifactExecutorApprovalAndCredentials(t *testing.T) {
	s, id, driver := claimedChangeFixture(t, "root")
	ctx := context.Background()
	_ = mustValue(s.ExecuteApprovedChange(ctx, "change", "attempt", "root"))
	if len(driver.statements) != 1 || driver.statements[0] != "SELECT 1" || len(mustValue(s.repository.ListHistory(ctx, id, 10))) != 0 {
		t.Fatal("review path substituted query/history", driver.statements)
	}
	for _, tc := range []struct{ update, restore string }{
		{`UPDATE database_changes SET script='SELECT 2'`, `UPDATE database_changes SET script='SELECT 1'`},
		{`UPDATE database_changes SET approval_hash='wrong'`, `UPDATE database_changes SET approval_hash='immutable-fixture'`},
		{`UPDATE database_changes SET cancellation_requested=1`, `UPDATE database_changes SET cancellation_requested=0`},
		{`UPDATE database_changes SET executor_id='bob'`, `UPDATE database_changes SET executor_id='root'`},
		{`UPDATE database_change_attempts SET state='queued'`, `UPDATE database_change_attempts SET state='running'`},
	} {
		_, e := s.pool.Writer.Exec(tc.update)
		mustOK(t, e)
		_, e = s.ExecuteApprovedChange(ctx, "change", "attempt", "root")
		assertErrorKind(t, e, core.Forbidden, "not claimed")
		_, e = s.pool.Writer.Exec(tc.restore)
		mustOK(t, e)
	}
	s.secrets.store.(*secretFixture).value = "fixture-passwore"
	_, e := s.ExecuteApprovedChange(ctx, "change", "attempt", "root")
	assertErrorKind(t, e, core.Conflict, "approval is stale")
	if len(driver.statements) != 1 {
		t.Fatal("rejected artifact executed", driver.statements)
	}
}

type preflightRevocationBoundary struct {
	*importSQLBoundary
	revoke func()
}

func (d *preflightRevocationBoundary) NativeGrants(context.Context, model.Config) ([]model.NativeGrant, error) {
	d.revoke()
	return []model.NativeGrant{{Child: "app", Operation: "db_query"}}, nil
}
func TestReviewedClaimRevalidatedAfterNativePreflight(t *testing.T) {
	s, _, driver := claimedChangeFixture(t, "bob")
	wrapped := &preflightRevocationBoundary{importSQLBoundary: driver, revoke: func() {
		_, e := s.pool.Writer.Exec(`UPDATE database_changes SET cancellation_requested=1`)
		mustOK(t, e)
	}}
	s.registry.drivers[model.Postgres] = wrapped
	_, e := s.ExecuteApprovedChange(context.Background(), "change", "attempt", "bob")
	assertErrorKind(t, e, core.Forbidden, "not claimed")
	if len(driver.statements) != 0 {
		t.Fatal("revoked after preflight reached SQL")
	}
}

func TestApprovedPreflightExplicitDenyOverridesReviewedAuthority(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	s.parser = loadSourceParser(t)
	_, e := s.pool.Writer.Exec(`UPDATE connections SET kind='postgres' WHERE id=?`, c.ID)
	mustOK(t, e)
	policy := policyFor(c.ID, "alice", []string{"discover", "change_execute"}, nil)
	policy.Rules = append(policy.Rules, access.AccessRule{ID: "deny-query", SubjectKind: access.SubjectUser, SubjectID: "alice", Effect: access.Deny, Operations: []string{"db_query"}})
	_ = storePolicy(t, s.pool, policy)
	e = s.PreflightApprovedChange(context.Background(), c.ID, "alice", testPtr("app"), "SELECT 1")
	assertErrorKind(t, e, core.Forbidden, "explicitly denied despite change approval")
}

type revokedExecutionBoundary struct {
	*importSQLBoundary
	entered, stopped chan struct{}
	cancels          atomic.Int32
}

func (d *revokedExecutionBoundary) RunTracked(ctx context.Context, _ model.Config, _ model.QueryRequest, token *model.CancelToken) (model.QueryResult, error) {
	token.Set(model.QueryHandle{Kind: model.PostgresBackendPID, ID: 42})
	close(d.entered)
	<-ctx.Done()
	close(d.stopped)
	return model.QueryResult{}, ctx.Err()
}
func (d *revokedExecutionBoundary) Cancel(context.Context, model.Config, model.QueryHandle) error {
	d.cancels.Add(1)
	return nil
}
func TestReviewedRunningRevocationAttemptsNativeCancellation(t *testing.T) {
	s, _, base := claimedChangeFixture(t, "root")
	driver := &revokedExecutionBoundary{importSQLBoundary: base, entered: make(chan struct{}), stopped: make(chan struct{})}
	s.registry.drivers[model.Postgres] = driver
	done := make(chan error, 1)
	go func() { _, e := s.ExecuteApprovedChange(context.Background(), "change", "attempt", "root"); done <- e }()
	select {
	case <-driver.entered:
	case <-time.After(time.Second):
		t.Fatal("reviewed native operation did not start")
	}
	_, e := s.pool.Writer.Exec(`UPDATE database_changes SET cancellation_requested=1`)
	mustOK(t, e)
	select {
	case e := <-done:
		assertErrorKind(t, e, core.Forbidden, "outcome requires reconciliation")
	case <-time.After(2 * time.Second):
		t.Fatal("review revocation not observed")
	}
	select {
	case <-driver.stopped:
	case <-time.After(time.Second):
		t.Fatal("revoked execution context not canceled")
	}
	if driver.cancels.Load() != 1 {
		t.Fatal("native cancellation not attempted", driver.cancels.Load())
	}
}
