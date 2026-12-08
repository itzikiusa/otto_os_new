package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/databasechanges"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"testing"
	"time"
)

func dbChangesAppFixture(t *testing.T, seed func(*state.Store)) *bootFixture {
	t.Helper()
	ctx := context.Background()
	store, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	if seed != nil {
		seed(store)
	}
	o := privateFixtureBootOptions(t)
	o.apiOrigin = "http://127.0.0.1:65535"
	app, e := newApplication(ctx, store, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(app.Close)
	return &bootFixture{app: app, store: store, options: o}
}
func TestIntegratedDatabaseChangesProtectedMount(t *testing.T) {
	f := dbChangesAppFixture(t, nil)
	root, token := seedAccount(t, f, "change-root", true)
	_, denied := seedAccount(t, f, "change-no-page", false)
	paths := []struct{ method, path string }{{"GET", ""}, {"POST", ""}, {"GET", "/missing"}, {"PUT", "/missing"}, {"GET", "/missing/executors"}, {"POST", "/missing/validate"}, {"POST", "/missing/submit"}, {"POST", "/missing/approve"}, {"POST", "/missing/reject"}, {"POST", "/missing/execute"}, {"POST", "/missing/cancel"}, {"POST", "/missing/reconcile"}}
	for _, p := range paths {
		path := "/api/v1/database-changes" + p.path
		status(t, call(t, f.app.handler, p.method, path, "{}", "", nil), 401)
		status(t, call(t, f.app.handler, p.method, path, "{}", denied, nil), 403)
	}
	status(t, call(t, f.app.handler, "DELETE", "/api/v1/database-changes", "", "", nil), 401)
	status(t, call(t, f.app.handler, "DELETE", "/api/v1/database-changes", "", denied, nil), 403)
	w := call(t, f.app.handler, "DELETE", "/api/v1/database-changes", "", token, nil)
	status(t, w, 405)
	if w.Header().Get("Allow") != "GET,HEAD,POST" {
		t.Fatal(w.Header())
	}
	conn, e := connectionsrepo.New(f.store).Create(context.Background(), connectionsrepo.NewConnection{Name: "source private", Kind: connectionsrepo.Postgres, Params: json.RawMessage(`{}`), CreatedBy: root.ID})
	if e != nil {
		t.Fatal(e)
	}
	body := `{"title":"Source change","script":"ALTER TABLE t ADD x int","targets":[{"connection_id":"` + conn.ID + `","node":"shop"}]}`
	w = call(t, f.app.handler, "POST", "/api/v1/database-changes", body, token, nil)
	status(t, w, 200)
	var c databasechanges.Change
	if e = json.Unmarshal(w.Body.Bytes(), &c); e != nil || c.ID == "" || c.Status != "draft" {
		t.Fatal(w.Body.String(), e)
	}
	if f.app.databaseChanges == nil || !f.app.databaseChanges.service.UsesStore(f.store) || !f.app.databaseChanges.service.UsesExplorer(f.app.database.db) {
		t.Fatal("database changes not borrowing actual app owners")
	}
	saved, e := f.app.databaseChanges.service.Repo.Get(context.Background(), c.ID)
	if e != nil || saved.Script != "ALTER TABLE t ADD x int" || saved.Targets[0].Node != "db:shop" {
		t.Fatal(saved, e)
	}
	base := "/api/v1/database-changes/" + c.ID
	status(t, call(t, f.app.handler, "GET", base, "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", base+"/executors", "", token, nil), 200)
	status(t, call(t, f.app.handler, "PUT", base, `{"revision":1,`+body[1:], token, nil), 200)
	// These error paths reach each real action without preflight/native SQL.
	status(t, call(t, f.app.handler, "POST", base+"/validate", `{"revision":2,"executor_id":"absent"}`, token, nil), 404)
	for _, action := range []string{"submit", "approve", "execute"} {
		status(t, call(t, f.app.handler, "POST", base+"/"+action, `{"revision":2}`, token, nil), 409)
	}
	status(t, call(t, f.app.handler, "POST", base+"/reject", `{"revision":2,"note":"source evidence"}`, token, nil), 409)
	status(t, call(t, f.app.handler, "POST", base+"/reconcile", `{"revision":2,"attempt_id":"absent","outcome":"failed","note":"source evidence"}`, token, nil), 400)
	status(t, call(t, f.app.handler, "POST", base+"/cancel", `{"revision":2}`, token, nil), 200)
	saved, e = f.app.databaseChanges.service.Repo.Get(context.Background(), c.ID)
	if e != nil || saved.Status != "cancelled" || saved.Revision != 2 {
		t.Fatal(saved, e)
	}
}
func TestIntegratedDatabaseChangesManagedApprovalAndExtraction(t *testing.T) {
	f := dbChangesAppFixture(t, nil)
	u, token := seedAccount(t, f, "managed-change-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "private", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "unlaunched-private", Title: "read only", CWD: ws.RootPath, CreatedBy: u.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := auth.New(f.store).IssueSessionAPIToken(context.Background(), u.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	w := call(t, f.app.handler, "POST", "/api/v1/database-changes", "{", managed, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.app.handler, "POST", "/api/v1/database-changes/missing/approve", "{", managed, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "person signed in") {
		t.Fatal(w.Body.String())
	}
	mcp, e := auth.New(f.store).IssueMCPToken(context.Background(), u.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	w = call(t, f.app.handler, "POST", "/api/v1/database-changes/missing/approve", "{", mcp, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "mcp-restricted") {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/database-changes", "{", token, nil), 400)
	status(t, call(t, f.app.handler, "POST", "/api/v1/database-changes", "{}", token, nil), 422)
	for _, path := range []string{"/api/v1/database-changes?before=a&before=b", "/api/v1/database-changes/%ff"} {
		w = call(t, f.app.handler, "HEAD", path, "", token, nil)
		status(t, w, 400)
		if w.Body.Len() != 0 {
			t.Fatal("HEAD body", w.Body.String())
		}
	}
}
func TestIntegratedDatabaseChangesBootRecoveryDoesNotReplay(t *testing.T) {
	var id, attempt string
	f := dbChangesAppFixture(t, func(store *state.Store) {
		ctx := context.Background()
		repo := databasechanges.NewRepository(store)
		c, e := repo.Create(ctx, databasechanges.Input{Title: "interrupted", Script: "ALTER TABLE never_execute ADD x int", Targets: []databasechanges.Target{{ConnectionID: "private-absent", Node: "db:private"}}}, "author", "author")
		if e != nil {
			t.Fatal(e)
		}
		snap := []databasechanges.Snapshot{{Target: c.Targets[0], Environment: "prod", PolicyRevision: 1, ConnectionFingerprint: "private"}}
		c, e = repo.Validate(ctx, c, "executor", snap, "author", "author")
		if e != nil {
			t.Fatal(e)
		}
		c, e = repo.Transition(ctx, c, "awaiting_review", "author", "author", "")
		if e != nil {
			t.Fatal(e)
		}
		c, e = repo.Transition(ctx, c, "approved", "reviewer", "reviewer", "")
		if e != nil {
			t.Fatal(e)
		}
		a, e := repo.Claim(ctx, c, snap, "executor", "executor")
		if e != nil {
			t.Fatal(e)
		}
		id, attempt = c.ID, a[0].ID
		if e = repo.StartAttempt(ctx, attempt); e != nil {
			t.Fatal(e)
		}
	})
	c, e := f.app.databaseChanges.service.Repo.Get(context.Background(), id)
	if e != nil || c.Status != "outcome_unknown" {
		t.Fatal(c, e)
	}
	attempts, e := f.app.databaseChanges.service.Repo.Attempts(context.Background(), id)
	if e != nil || len(attempts) != 1 || attempts[0].ID != attempt || attempts[0].State != "outcome_unknown" {
		t.Fatal(attempts, e)
	}
	var n int
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM database_change_events WHERE change_id=? AND action='recovered'`, id).Scan(&n); e != nil || n != 1 {
		t.Fatal(n, e)
	}
}

type dbChangesBlockingBody struct {
	entered, closed chan struct{}
	enter, close    sync.Once
}

func (b *dbChangesBlockingBody) Read([]byte) (int, error) {
	b.enter.Do(func() { close(b.entered) })
	<-b.closed
	return 0, errors.New("private body closed")
}
func (b *dbChangesBlockingBody) Close() error { b.close.Do(func() { close(b.closed) }); return nil }
func TestIntegratedDatabaseChangesCloseJoinsAcceptedBody(t *testing.T) {
	f := dbChangesAppFixture(t, nil)
	_, token := seedAccount(t, f, "close-change-root", true)
	body := &dbChangesBlockingBody{entered: make(chan struct{}), closed: make(chan struct{})}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/database-changes", body)
	r.Host = "localhost"
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = "127.0.0.1:12345"
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(w, r) }()
	select {
	case <-body.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("body never admitted")
	}
	closed := make(chan struct{})
	go func() { f.app.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("app did not join accepted body")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("request still running after app close")
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("original body not closed")
	}
	if _, _, e := f.app.databaseChanges.service.Admit(context.Background()); e == nil {
		t.Fatal("domain admitted work after shutdown")
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/database-changes", "", token, nil), 503)
	var n int
	if e := f.store.Reader.QueryRow(`SELECT 1`).Scan(&n); e != nil || n != 1 {
		t.Fatal("borrowed store closed", e)
	}
}

func TestIntegratedDatabaseChangesResourcePermissionIntersection(t *testing.T) {
	f := dbChangesAppFixture(t, nil)
	ctx := context.Background()
	owner, _ := seedAccount(t, f, "resource-owner", true)
	u, token := seedAccount(t, f, "resource-submitter", false)
	c, e := connectionsrepo.New(f.store).Create(ctx, connectionsrepo.NewConnection{Name: "resource controlled", Kind: connectionsrepo.Postgres, Params: json.RawMessage(`{}`), CreatedBy: owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	repo := access.NewResourceAccessRepo(f.store)
	p, e := repo.GetPolicy(ctx, access.Connection, c.ID)
	if e != nil {
		t.Fatal(e)
	}
	children := []string{"shop"}
	p.Mode = access.Enforced
	p.Rules = []access.AccessRule{{ID: "grant", SubjectKind: access.SubjectUser, SubjectID: u.ID, Effect: access.Allow, Operations: []string{"discover", "change_submit"}, Children: &children}}
	p, e = repo.PutPolicy(ctx, p, p.Revision, access.AccessActor{RealUserID: owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	body := `{"title":"Scoped change","script":"ALTER TABLE t ADD x int","targets":[{"connection_id":"` + c.ID + `","node":"shop"}]}`
	status(t, call(t, f.app.handler, "POST", "/api/v1/database-changes", body, token, nil), 403)
	if e = access.NewGrantsRepo(f.store).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/database-changes", body, token, nil), 200)
	p.Rules = append(p.Rules, access.AccessRule{ID: "deny", SubjectKind: access.SubjectUser, SubjectID: u.ID, Effect: access.Deny, Operations: []string{"change_submit"}, Children: &children})
	if _, e = repo.PutPolicy(ctx, p, p.Revision, access.AccessActor{RealUserID: owner.ID}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/database-changes", body, token, nil), 403)
}
