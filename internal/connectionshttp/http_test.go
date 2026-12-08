package connectionshttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type policyFake struct {
	private, enforced bool
	calls             []string
	deny              map[string]bool
	initialized       int
}

func (p *policyFake) gate(s string) error {
	p.calls = append(p.calls, s)
	if p.deny[s] {
		return core.Error{Kind: core.Forbidden, Detail: s}
	}
	return nil
}
func (p *policyFake) Feature(_ context.Context, _ auth.Context, cap string) error {
	return p.gate("feature:" + cap)
}
func (p *policyFake) Workspace(_ context.Context, _ auth.Context, ws string, role auth.Role) error {
	return p.gate("workspace:" + ws + ":" + string(role))
}
func (p *policyFake) Enforced(context.Context, string) (bool, error) { return p.enforced, nil }
func (p *policyFake) Authorize(_ context.Context, _ auth.Context, _ connectionsrepo.Connection, op string) error {
	return p.gate("resource:" + op)
}
func (p *policyFake) OwnerPrivate(context.Context) (bool, error) { return p.private, nil }
func (p *policyFake) InitializeOwner(_ context.Context, _ auth.Context, _ connectionsrepo.Connection, ops []string) error {
	p.initialized++
	if len(ops) != 14 {
		return errors.New("owner policy ops missing")
	}
	return p.gate("initialize")
}

type fixture struct {
	h         http.Handler
	s         *state.Store
	repo      *connectionsrepo.ConnectionsRepo
	secret    *secrets.FileStore
	secretDir string
	p         *policyFake
	a         auth.Context
	mu        sync.Mutex
	forgot    []string
	closed    []string
	opens     int
}

func setup(t *testing.T) *fixture {
	t.Helper()
	s, e := connectionsHTTPFeatureOpen(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	_, e = s.Writer.Exec(`INSERT INTO users(id,username,password_hash,created_at,is_root)VALUES('root','root','fixture','2026-01-01T00:00:00Z',1),('other','other','fixture','2026-01-01T00:00:00Z',0);INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','Workspace','/tmp','2026-01-01T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	u := identity.User{ID: "root", IsRoot: true}
	f := &fixture{s: s, repo: connectionsrepo.New(s), secret: secrets.NewFileStore(t.TempDir()), p: &policyFake{deny: map[string]bool{}}, a: auth.Context{RealUser: u, EffectiveUser: u}}
	f.secretDir = t.TempDir()
	f.secret = secrets.NewFileStore(f.secretDir)
	f.h, e = New(Options{Repo: f.repo, Secrets: f.secret, Policy: f.p, Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Validate: func(connectionsrepo.ConnectionKind, json.RawMessage, bool) error { return nil }, ForgetSecret: func(k string) { f.forgot = append(f.forgot, k) }, CloseConnection: func(_ context.Context, id string) { f.closed = append(f.closed, id) }})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func req(t *testing.T, f *fixture, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func conn(t *testing.T, w *httptest.ResponseRecorder) connectionsrepo.Connection {
	t.Helper()
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var c connectionsrepo.Connection
	if e := json.Unmarshal(w.Body.Bytes(), &c); e != nil {
		t.Fatal(e)
	}
	return c
}
func create(t *testing.T, f *fixture) connectionsrepo.Connection {
	t.Helper()
	return conn(t, req(t, f, "POST", "/workspaces/w/connections", `{"name":"DB","kind":"postgres","params":{"host":"host","user":"user"},"secret":"private-old","environment":"prod","read_only":true,"first_command":"old","section_id":null}`))
}
func TestCreateGlobalSecretOpaqueAndPatchSemantics(t *testing.T) {
	f := setup(t)
	c := create(t, f)
	if c.WorkspaceID != nil || c.SecretRef == nil || *c.SecretRef != "conn-"+c.ID || f.p.initialized != 1 {
		t.Fatal("create identity", c.ID)
	}
	v, ok, e := f.secret.Get(*c.SecretRef)
	if e != nil || !ok || v != "private-old" {
		t.Fatal("secret ref", e)
	}
	w := req(t, f, "GET", "/workspaces/w/connections", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "private-old") {
		t.Fatal("leaked", w.Code)
	}
	w = req(t, f, "GET", "/connections/"+c.ID, "")
	if w.Code != 405 {
		t.Fatal("invented GET", w.Code)
	}
	updated := conn(t, req(t, f, "PATCH", "/connections/"+c.ID, `{"name":"Renamed","kind":"postgres","params":{"host":"host","user":"user"}}`))
	if updated.Environment != connectionsrepo.Prod || !updated.ReadOnly || updated.FirstCommand != nil || updated.SecretRef == nil || *updated.SecretRef != *c.SecretRef {
		t.Fatal("patch protections/null semantics")
	}
	updated = conn(t, req(t, f, "PATCH", "/connections/"+c.ID, `{"name":"Renamed","kind":"postgres","params":{"host":"host","user":"user"},"secret":"new-private"}`))
	if *updated.SecretRef == *c.SecretRef {
		t.Fatal("credential overwritten in place")
	}
	_, ok, e = f.secret.Get(*c.SecretRef)
	if e != nil || ok {
		t.Fatal("old credential not reclaimed")
	}
	if len(f.forgot) != 2 {
		t.Fatal("tester cache not evicted", f.forgot)
	}
	w = req(t, f, "DELETE", "/connections/"+c.ID, "")
	if w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	_, ok, e = f.secret.Get(*updated.SecretRef)
	if e != nil || ok {
		t.Fatal("deleted credential retained")
	}
}
func TestFailedSQLiteRotationRetainsOldSecretAndReclaimsNew(t *testing.T) {
	f := setup(t)
	c := create(t, f)
	_, e := f.s.Writer.Exec("CREATE TRIGGER reject_conn_update BEFORE UPDATE ON connections BEGIN SELECT RAISE(ABORT,'fixture SQL failure');END")
	if e != nil {
		t.Fatal(e)
	}
	w := req(t, f, "PATCH", "/connections/"+c.ID, `{"name":"Fail","kind":"postgres","params":{"host":"host","user":"user"},"secret":"private-new"}`)
	if w.Code != 500 {
		t.Fatal(w.Code, w.Body.String())
	}
	stored, e := f.repo.Get(context.Background(), c.ID)
	if e != nil || *stored.SecretRef != *c.SecretRef {
		t.Fatal("failed commit changed ref", e)
	}
	v, ok, e := f.secret.Get(*c.SecretRef)
	if e != nil || !ok || v != "private-old" {
		t.Fatal("old credential destroyed", e)
	}
	b, e := os.ReadFile(filepath.Join(f.secretDir, "secrets.json"))
	if e != nil {
		t.Fatal(e)
	}
	var entries map[string]string
	if json.Unmarshal(b, &entries) != nil || len(entries) != 1 {
		t.Fatal("new credential was not reclaimed")
	}
}
func TestRootProvisioningOwnerPrivateAndEnforcedRedaction(t *testing.T) {
	f := setup(t)
	f.a.EffectiveUser = identity.User{ID: "other"}
	w := req(t, f, "POST", "/workspaces/w/connections", `{"name":"X","kind":"ssh","params":{"host":"host"}}`)
	if w.Code != 403 {
		t.Fatal("nonroot provisioned", w.Code)
	}
	f.a = auth.Context{RealUser: identity.User{ID: "root", IsRoot: true}, EffectiveUser: identity.User{ID: "root", IsRoot: true}}
	c := create(t, f)
	f.a.EffectiveUser = identity.User{ID: "other"}
	f.p.private = true
	w = req(t, f, "GET", "/workspaces/w/connections", "")
	if w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal("owner private list", w.Code, w.Body.String())
	}
	w = req(t, f, "DELETE", "/connections/"+c.ID, "")
	if w.Code != 403 {
		t.Fatal("owner private delete", w.Code)
	}
	f.p.enforced = true
	f.p.deny["resource:configure"] = true
	w = req(t, f, "GET", "/workspaces/w/connections", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var list []connectionsrepo.Connection
	if e := json.Unmarshal(w.Body.Bytes(), &list); e != nil || len(list) != 1 || string(list[0].Params) != "{}" || list[0].SecretRef != nil || list[0].FirstCommand != nil {
		t.Fatal("governed profile not redacted", e)
	}
	f.p.deny["resource:discover"] = true
	w = req(t, f, "GET", "/workspaces/w/connections", "")
	if w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal("hidden resource exposed", w.Code, w.Body.String())
	}
}
func TestMongoInlinePasswordMovesToOpaqueReference(t *testing.T) {
	f := setup(t)
	c := conn(t, req(t, f, "POST", "/workspaces/w/connections", `{"name":"Mongo","kind":"mongodb","params":{"conn_string":"mongodb://alice:p%40ss%3A%2F%25@one:27017,two:27018/db?authSource=admin&tls=true"}}`))
	if strings.Contains(string(c.Params), "p%40") || !strings.Contains(string(c.Params), "{secret}") || c.SecretRef == nil {
		t.Fatal("inline credential persisted")
	}
	v, ok, e := f.secret.Get(*c.SecretRef)
	if e != nil || !ok || v != "p@ss:/%" {
		t.Fatal("URI credential decode", e)
	}
	w := req(t, f, "POST", "/workspaces/w/connections", `{"name":"Bad","kind":"mongodb","params":{"conn_string":"mongodb://u:sensitive%XX@host/db"}}`)
	if w.Code != 400 || strings.Contains(w.Body.String(), "sensitive") {
		t.Fatal("bad URI leaked", w.Code, w.Body.String())
	}
	legacy, e := f.repo.Create(context.Background(), connectionsrepo.NewConnection{Name: "Legacy", Kind: connectionsrepo.Mongodb, Params: json.RawMessage(`{"conn_string":"mongodb://u:legacy-inline@host/db"}`), CreatedBy: "root"})
	if e != nil {
		t.Fatal(e)
	}
	w = req(t, f, "GET", "/workspaces/w/connections", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "legacy-inline") {
		t.Fatal("legacy list leaked", w.Code, w.Body.String())
	}
	after, e := f.repo.Get(context.Background(), legacy.ID)
	if e != nil || after.SecretRef == nil || strings.Contains(string(after.Params), "legacy-inline") {
		t.Fatal("legacy credential not migrated", e)
	}
}
func TestScopedCredentialsCannotReachConnectionFeatureRoutes(t *testing.T) {
	for _, kind := range []string{"share", "mcp"} {
		t.Run(kind, func(t *testing.T) {
			f := setup(t)
			if kind == "share" {
				f.a.Scope = &auth.SessionScope{}
			} else {
				f.a.MCPOnly = true
			}
			w := req(t, f, "GET", "/workspaces/w/connections", "")
			if w.Code != 403 {
				t.Fatal("restricted credential reached connection library", w.Code, w.Body.String())
			}
		})
	}
}
func TestDisabledActorAfterAuthenticationCannotProvision(t *testing.T) {
	f := setup(t)
	if _, e := f.s.Writer.Exec("UPDATE users SET disabled=1 WHERE id='root'"); e != nil {
		t.Fatal(e)
	}
	w := req(t, f, "POST", "/workspaces/w/connections", `{"name":"Blocked","kind":"ssh","params":{"host":"host"}}`)
	if w.Code != 403 {
		t.Fatal("disabled current actor provisioned", w.Code, w.Body.String())
	}
	rows, e := f.repo.ListVisible(context.Background(), "w")
	if e != nil || len(rows) != 0 {
		t.Fatal("disabled actor created a row", e)
	}
}
func TestParamsValueMaterializesDuplicateMapKeys(t *testing.T) {
	f := setup(t)
	w := req(t, f, "POST", "/workspaces/w/connections", `{"name":"Duplicate params","kind":"ssh","params":{"host":"first-private","host":"second"}}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), "first-private") {
		t.Fatal("params did not materialize last-wins Value", w.Code, w.Body.String())
	}
	c := conn(t, w)
	var p map[string]string
	if json.Unmarshal(c.Params, &p) != nil || p["host"] != "second" {
		t.Fatal("duplicate Value lost latest map value")
	}
}
func TestJSONExtractionPrecedesHandlerResourceAndRoleLookups(t *testing.T) {
	f := setup(t)
	f.p.deny["workspace:w:editor"] = true
	w := req(t, f, "POST", "/workspaces/w/connections", `{"name":true}`)
	if w.Code != 422 {
		t.Fatal("handler role masked source JSON extractor", w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{{"PATCH", "/connections/missing", `{}`, 422}, {"PATCH", "/connections/missing/pin", `{}`, 422}, {"POST", "/connections/missing/open", `{"title":`, 400}} {
		w = req(t, f, tc.method, tc.path, tc.body)
		if w.Code != tc.want {
			t.Fatal("resource lookup masked JSON extraction", tc.path, w.Code, w.Body.String())
		}
	}
}
func TestSourceUnitEnumMapRequests(t *testing.T) {
	f := setup(t)
	c := conn(t, req(t, f, "POST", "/workspaces/w/connections", `{"name":"Enum map","kind":{"ssh":null},"params":{"host":"host"},"environment":{"prod":null}}`))
	if c.Kind != connectionsrepo.SSH || c.Environment != connectionsrepo.Prod {
		t.Fatal("source unit-enum map not materialized")
	}
}
func TestPatchSecretParamsAndDeleteEvictActivePoolAndNilCallbackIsSafe(t *testing.T) {
	f := setup(t)
	c := conn(t, req(t, f, "POST", "/workspaces/w/connections", `{"name":"Maria","kind":"mysql","params":{"host":"127.0.0.1","port":3306,"user":"otto"},"secret":"secret-v1","environment":"dev","read_only":false}`))
	if len(f.closed) != 0 {
		t.Fatal("create unexpectedly evicted connection", f.closed)
	}
	// Rename-only PATCH leaves live pools undisturbed.
	_ = conn(t, req(t, f, "PATCH", "/connections/"+c.ID, `{"name":"Maria Renamed","kind":"mysql","params":{"host":"127.0.0.1","port":3306,"user":"otto"},"environment":"dev","read_only":false}`))
	if len(f.closed) != 0 {
		t.Fatal("rename-only patch evicted active pool", f.closed)
	}
	// Same-length secret rotation must evict active pools and forget cached secret refs.
	_ = conn(t, req(t, f, "PATCH", "/connections/"+c.ID, `{"name":"Maria Renamed","kind":"mysql","params":{"host":"127.0.0.1","port":3306,"user":"otto"},"secret":"secret-v2","environment":"dev","read_only":false}`))
	if len(f.closed) != 1 || f.closed[0] != c.ID {
		t.Fatal("secret rotation did not evict active pool", f.closed)
	}
	// Params change without secret rotation must also evict active pools.
	_ = conn(t, req(t, f, "PATCH", "/connections/"+c.ID, `{"name":"Maria Renamed","kind":"mysql","params":{"host":"127.0.0.1","port":3307,"user":"otto"},"environment":"dev","read_only":false}`))
	if len(f.closed) != 2 || f.closed[1] != c.ID {
		t.Fatal("params update did not evict active pool", f.closed)
	}
	// DELETE must evict active pools.
	w := req(t, f, "DELETE", "/connections/"+c.ID, "")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(f.closed) != 3 || f.closed[2] != c.ID {
		t.Fatal("delete did not evict active pool", f.closed)
	}
	// Backwards compatibility: nil CloseConnection and ForgetSecret callbacks must not panic.
	nilHandler, e := New(Options{
		Repo:     f.repo,
		Secrets:  f.secret,
		Policy:   f.p,
		Resolve:  func(*http.Request) (auth.Context, error) { return f.a, nil },
		Validate: func(connectionsrepo.ConnectionKind, json.RawMessage, bool) error { return nil },
	})
	if e != nil {
		t.Fatal(e)
	}
	f.h = nilHandler
	c2 := conn(t, req(t, f, "POST", "/workspaces/w/connections", `{"name":"NilCB","kind":"mysql","params":{"host":"127.0.0.1","port":3306},"secret":"secret-v1"}`))
	_ = conn(t, req(t, f, "PATCH", "/connections/"+c2.ID, `{"name":"NilCB","kind":"mysql","params":{"host":"127.0.0.1","port":3307},"secret":"secret-v2"}`))
	w = req(t, f, "DELETE", "/connections/"+c2.ID, "")
	if w.Code != 204 {
		t.Fatal("nil callbacks failed delete", w.Code, w.Body.String())
	}
}
