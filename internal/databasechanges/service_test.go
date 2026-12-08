package databasechanges

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/model"
	"otto/internal/identity"
	"otto/internal/state"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type mockExplorer struct {
	mu          sync.Mutex
	fingerprint string
	calls       int
	run         func(context.Context, string, string, string) (model.QueryResult, error)
}

func (m *mockExplorer) PreflightApprovedChange(context.Context, string, string, *string, string) error {
	return nil
}
func (m *mockExplorer) ChangeTargetFingerprint(context.Context, string, string, *string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.fingerprint, nil
}
func (m *mockExplorer) ExecuteApprovedChange(ctx context.Context, c, a, u string) (model.QueryResult, error) {
	m.mu.Lock()
	m.calls++
	run := m.run
	m.mu.Unlock()
	if run != nil {
		return run(ctx, c, a, u)
	}
	return model.EmptyResult(), nil
}

type mockAuthenticator struct {
	mu      sync.Mutex
	a       auth.Context
	failure error
}

func (m *mockAuthenticator) Authenticate(context.Context, string) (auth.Context, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.a, m.failure
}
func serviceFixture(t *testing.T) (*Service, *mockExplorer, *mockAuthenticator, []identity.User, Input) {
	t.Helper()
	ctx := context.Background()
	pool, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { pool.Close() })
	users := []identity.User{}
	for _, name := range []string{"author", "reviewer", "executor"} {
		u, e := identity.New(pool).Create(ctx, name, "private-fixture", name, true)
		if e != nil {
			t.Fatal(e)
		}
		users = append(users, u)
	}
	conn, e := connectionsrepo.New(pool).Create(ctx, connectionsrepo.NewConnection{Name: "private", Kind: connectionsrepo.Postgres, Params: json.RawMessage(`{}`), Environment: connectionsrepo.Prod, CreatedBy: users[0].ID})
	if e != nil {
		t.Fatal(e)
	}
	db := &mockExplorer{fingerprint: "fixture-fingerprint"}
	tokens := &mockAuthenticator{a: auth.Context{RealUser: users[2], EffectiveUser: users[2]}}
	s, e := New(Options{Store: pool, Explorer: db, Authenticator: tokens, Lifecycle: context.Background()})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close(context.Background()) })
	return s, db, tokens, users, Input{Title: " Change ", Script: "ALTER TABLE t ADD x int", Targets: []Target{{ConnectionID: conn.ID, Node: " shop "}}}
}
func actor(u identity.User) auth.Context { return auth.Context{RealUser: u, EffectiveUser: u} }
func serviceApproved(t *testing.T, s *Service, u []identity.User, in Input) Change {
	t.Helper()
	ctx := context.Background()
	c, e := s.Create(ctx, actor(u[0]), in)
	if e != nil {
		t.Fatal(e)
	}
	c, e = s.Validate(ctx, actor(u[0]), c.ID, c.Revision, u[2].ID)
	if e != nil {
		t.Fatal(e)
	}
	c, e = s.Submit(ctx, actor(u[0]), c.ID, c.Revision, "")
	if e != nil {
		t.Fatal(e)
	}
	c, e = s.Review(ctx, actor(u[1]), c.ID, c.Revision, "", true)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestNormalizeSourceCanonicalTargetsCannotAliasLock(t *testing.T) {
	i := input()
	i.Targets = append(i.Targets, Target{ConnectionID: "conn", Node: "shop"})
	if _, e := Normalize(i); e == nil {
		t.Fatal("duplicatealias")
	}
	i = input()
	i.Title = " test "
	i.Targets[0].Node = " db:shop "
	v, e := Normalize(i)
	if e != nil || v.Title != "test" || v.Targets[0].Node != "db:shop" {
		t.Fatal(v, e)
	}
	for _, bad := range []string{"", "db:", "db:x/y", "db:x:y", "db:x\x00"} {
		i = input()
		i.Targets[0].Node = bad
		if _, e = Normalize(i); e == nil {
			t.Fatal(bad)
		}
	}
}
func TestResultProgressIncludesEveryNestedFailure(t *testing.T) {
	r := model.EmptyResult()
	f := model.EmptyResult()
	f.Errored = true
	r.MoreResults = append(r.MoreResults, f)
	if ok, n := ResultProgress(r); ok || n != 1 {
		t.Fatal(ok, n)
	}
	nested := model.EmptyResult()
	nested.MoreResults = append(nested.MoreResults, r)
	if ok, n := ResultProgress(nested); ok || n != 2 {
		t.Fatal(ok, n)
	}
	if ok, n := ResultProgress(model.EmptyResult()); !ok || n != 1 {
		t.Fatal(ok, n)
	}
}
func TestFullWorkflowAndFreshCredentialsPreventStaleExecution(t *testing.T) {
	s, db, _, users, in := serviceFixture(t)
	c := serviceApproved(t, s, users, in)
	db.mu.Lock()
	db.fingerprint = "rotated"
	db.mu.Unlock()
	if _, e := s.Execute(context.Background(), actor(users[2]), "token", c.ID, c.Revision); e == nil {
		t.Fatal("stalefingerprint")
	}
	db.mu.Lock()
	calls := db.calls
	db.fingerprint = "fixture-fingerprint"
	db.mu.Unlock()
	if calls != 0 {
		t.Fatal("staleattemptsent")
	}
	v, e := s.Execute(context.Background(), actor(users[2]), "token", c.ID, c.Revision)
	if e != nil || v.Status != "running" {
		t.Fatal(v, e)
	}
	deadline := time.Now().Add(time.Second)
	for {
		v, e = s.Repo.Get(context.Background(), c.ID)
		if e != nil {
			t.Fatal(e)
		}
		if v.Status != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("rolloutnotfinished")
		}
		time.Sleep(time.Millisecond)
	}
	if v.Status != "succeeded" {
		t.Fatal(v)
	}
	if _, e = s.Execute(context.Background(), actor(users[2]), "token", c.ID, c.Revision); e == nil {
		t.Fatal("doubleclickreplay")
	}
}
func TestReadOnlyAndInvalidExecutorStopBeforeNativeIO(t *testing.T) {
	s, db, _, users, in := serviceFixture(t)
	ctx := context.Background()
	c, e := s.Create(ctx, actor(users[0]), in)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Validate(ctx, actor(users[1]), c.ID, c.Revision, users[2].ID); e == nil {
		t.Fatal("nonauthorvalidate")
	}
	if _, e = s.options.Store.Writer.Exec(`UPDATE connections SET read_only=1 WHERE id=?`, in.Targets[0].ConnectionID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Validate(ctx, actor(users[0]), c.ID, c.Revision, users[2].ID); e == nil {
		t.Fatal("readonly")
	}
	if db.calls != 0 {
		t.Fatal("nativeio")
	}
}
func TestExecutionChildMustJoinBeforeServiceClose(t *testing.T) {
	s, db, _, users, in := serviceFixture(t)
	started := make(chan struct{})
	release := make(chan struct{})
	db.run = func(ctx context.Context, _, _, _ string) (model.QueryResult, error) {
		close(started)
		<-release
		return model.EmptyResult(), nil
	}
	c := serviceApproved(t, s, users, in)
	_, e := s.Execute(context.Background(), actor(users[2]), "token", c.ID, c.Revision)
	if e != nil {
		t.Fatal(e)
	}
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e = s.Close(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("falsejoined", e)
	}
	close(release)
	ctx2, done := context.WithTimeout(context.Background(), time.Second)
	defer done()
	if e = s.Close(ctx2); e != nil {
		t.Fatal(e)
	}
	var n int
	if e = s.options.Store.Reader.QueryRow(`SELECT 1`).Scan(&n); e != nil || n != 1 {
		t.Fatal("borrowedstoreclosed", e)
	}
	if _, _, e = s.Admit(context.Background()); e == nil {
		t.Fatal("lateadmit")
	}
}
func TestTokenGateMatchesSourceWithoutInventingManagedRestriction(t *testing.T) {
	a := auth.Context{}
	for _, v := range []auth.Context{{Scope: &auth.SessionScope{}}, {MCPOnly: true}, {MCPScope: &auth.MCPScope{}}, {MCPInternal: true}} {
		if e := TokenGate(v); e == nil {
			t.Fatal(v)
		}
	}
	sid := "managed"
	a.ManagedSessionID = &sid
	if e := TokenGate(a); e != nil {
		t.Fatal(e)
	}
}
func TestAuthorizationPageWorkspaceResourceDeniesIntersect(t *testing.T) {
	s, _, _, _, in := serviceFixture(t)
	in.Targets[0].Node = "db:shop"
	ctx := context.Background()
	pool := s.options.Store
	u, e := identity.New(pool).Create(ctx, "member", "hash", "Member", false)
	if e != nil {
		t.Fatal(e)
	}
	pr := access.NewResourceAccessRepo(pool)
	p, e := pr.GetPolicy(ctx, access.Connection, in.Targets[0].ConnectionID)
	if e != nil {
		t.Fatal(e)
	}
	children := []string{"shop"}
	p.Mode = access.Enforced
	p.Rules = []access.AccessRule{{ID: "grant", SubjectKind: access.SubjectUser, SubjectID: u.ID, Effect: access.Allow, Operations: []string{"discover", "change_submit"}, Children: &children}}
	p, e = pr.PutPolicy(ctx, p, p.Revision, access.AccessActor{RealUserID: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Authorize(ctx, u, in.Targets, "change_submit"); e == nil {
		t.Fatal("pagegrantmissing")
	}
	if e = access.NewGrantsRepo(pool).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	if e = s.Authorize(ctx, u, in.Targets, "change_submit"); e != nil {
		t.Fatal(e)
	}
	if e = s.Authorize(ctx, u, in.Targets, "change_execute"); e == nil {
		t.Fatal("executegrantmissing")
	}
	hidden := []Target{{ConnectionID: in.Targets[0].ConnectionID, Node: "db:hidden"}}
	if e = s.Authorize(ctx, u, hidden, "change_submit"); e == nil {
		t.Fatal("hiddenchild")
	}
	p.Rules = append(p.Rules, access.AccessRule{ID: "deny", SubjectKind: access.SubjectUser, SubjectID: u.ID, Effect: access.Deny, Operations: []string{"change_submit"}, Children: &children})
	if _, e = pr.PutPolicy(ctx, p, p.Revision, access.AccessActor{RealUserID: u.ID}); e != nil {
		t.Fatal(e)
	}
	if e = s.Authorize(ctx, u, in.Targets, "change_submit"); e == nil {
		t.Fatal("denyignored")
	}
	p, e = pr.GetPolicy(ctx, access.Connection, in.Targets[0].ConnectionID)
	if e != nil {
		t.Fatal(e)
	}
	p.Rules = p.Rules[:len(p.Rules)-1]
	if _, e = pr.PutPolicy(ctx, p, p.Revision, access.AccessActor{RealUserID: u.ID}); e != nil {
		t.Fatal(e)
	}
	if _, e = pool.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('foreign','Foreign','/tmp',datetime('now'))`); e != nil {
		t.Fatal(e)
	}
	if _, e = pool.Writer.Exec(`UPDATE connections SET workspace_id='foreign' WHERE id=?`, in.Targets[0].ConnectionID); e != nil {
		t.Fatal(e)
	}
	if e = s.Authorize(ctx, u, in.Targets, "change_submit"); e == nil {
		t.Fatal("resourcegrantwidensworkspace")
	}

}

func TestLiveCredentialRevocationRecordsUnknownWithoutLateSuccess(t *testing.T) {
	s, db, tokens, users, in := serviceFixture(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	db.run = func(context.Context, string, string, string) (model.QueryResult, error) {
		close(started)
		<-release
		return model.EmptyResult(), nil
	}
	c := serviceApproved(t, s, users, in)
	if _, e := s.Execute(context.Background(), actor(users[2]), "private-token", c.ID, c.Revision); e != nil {
		t.Fatal(e)
	}
	<-started
	tokens.mu.Lock()
	tokens.failure = errors.New("fixture token revoked")
	tokens.mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for {
		v, e := s.Repo.Get(context.Background(), c.ID)
		if e != nil {
			t.Fatal(e)
		}
		if v.CancellationRequested {
			if v.Status != "outcome_unknown" {
				t.Fatal(v)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("live revocation not observed")
		}
		time.Sleep(time.Millisecond)
	}
	once.Do(func() { close(release) })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e := s.Close(ctx); e != nil {
		t.Fatal(e)
	}
	v, e := s.Repo.Get(context.Background(), c.ID)
	if e != nil || v.Status != "outcome_unknown" {
		t.Fatal(v, e)
	}
	attempts, e := s.Repo.Attempts(context.Background(), c.ID)
	if e != nil || len(attempts) != 1 || attempts[0].State != "outcome_unknown" {
		t.Fatal(attempts, e)
	}
}

func TestHistoricalSQLIsFilteredByOriginalTargetScope(t *testing.T) {
	s, _, _, users, in := serviceFixture(t)
	ctx := context.Background()
	in.Targets[0].Node = "db:old"
	c, e := s.Create(ctx, actor(users[0]), in)
	if e != nil {
		t.Fatal(e)
	}
	in.Targets[0].Node = "db:new"
	c, e = s.Revise(ctx, actor(users[0]), c.ID, c.Revision, in)
	if e != nil {
		t.Fatal(e)
	}
	u, e := identity.New(s.options.Store).Create(ctx, "limited", "hash", "Limited", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(s.options.Store).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	pr := access.NewResourceAccessRepo(s.options.Store)
	p, e := pr.GetPolicy(ctx, access.Connection, in.Targets[0].ConnectionID)
	if e != nil {
		t.Fatal(e)
	}
	children := []string{"new"}
	p.Mode = access.Enforced
	p.Rules = []access.AccessRule{{ID: "limited", SubjectKind: access.SubjectUser, SubjectID: u.ID, Effect: access.Allow, Operations: []string{"discover", "change_submit"}, Children: &children}}
	if _, e = pr.PutPolicy(ctx, p, p.Revision, access.AccessActor{RealUserID: users[0].ID}); e != nil {
		t.Fatal(e)
	}
	d, e := s.Detail(ctx, actor(u), c.ID)
	if e != nil || len(d.History) != 1 || d.History[0].Action != "revised" {
		t.Fatal(d, e)
	}
	if _, e = s.options.Store.Writer.Exec(`UPDATE database_change_events SET data_json='{"targets":null}' WHERE id=?`, d.History[0].ID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Detail(ctx, actor(u), c.ID); e == nil {
		t.Fatal("null historical Vec accepted")
	}
}
