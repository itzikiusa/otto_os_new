package workspacehttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type fixture struct {
	s        *state.Store
	repo     *workspaces.Repo
	a        auth.Context
	h        http.Handler
	home     string
	readonly bool
	guardErr error
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "workspace.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	f := &fixture{s: s, repo: workspaces.New(s), home: t.TempDir()}
	for _, id := range []string{"root", "alice", "bob"} {
		if _, e = s.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES(?,?,'fixture',?,?,'2026-01-01T00:00:00Z')`, id, id, id, id == "root"); e != nil {
			t.Fatal(e)
		}
	}
	f.as("alice")
	if _, e = f.repo.EnsureScratch(ctx, f.home); e != nil {
		t.Fatal(e)
	}
	f.h, e = New(Options{Repo: f.repo, Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Policy: NewPolicy(s, f.guard), Home: func() (string, bool) { return f.home, true }})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *fixture) as(id string) {
	u := identity.User{ID: id, IsRoot: id == "root"}
	f.a = auth.Context{RealUser: u, EffectiveUser: u}
}
func (f *fixture) guard(r *http.Request, a auth.Context, _ string) error {
	if f.guardErr != nil {
		return f.guardErr
	}
	if a.ManagedSessionID != nil && f.readonly && r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS" {
		return core.Error{Kind: core.Forbidden, Detail: "this agent session is read-only: it may read but not change anything"}
	}
	return nil
}
func call(f *fixture, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://fixture"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func decodeWorkspace(t *testing.T, w *httptest.ResponseRecorder) workspaces.Workspace {
	t.Helper()
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var v workspaces.Workspace
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func create(t *testing.T, f *fixture) workspaces.Workspace {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"name": " Workspace ", "root_path": filepath.Join(f.home, "created")})
	return decodeWorkspace(t, call(f, "POST", "/api/v1/workspaces", string(body)))
}
func TestRequiredDependenciesAndNoPermissivePolicy(t *testing.T) {
	if _, e := New(Options{}); e == nil {
		t.Fatal("missing dependencies accepted")
	}
	f := setup(t)
	if NewPolicy(f.s, nil) != nil {
		t.Fatal("missing actual request policy accepted")
	}
	f.guardErr = core.Error{Kind: core.Forbidden, Detail: "fixture policy refused"}
	if w := call(f, "POST", "/api/v1/workspaces", `{"name":"X","root_path":"~/refused"}`); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e := os.Stat(filepath.Join(f.home, "refused")); !os.IsNotExist(e) {
		t.Fatal("policy denied after filesystem side effect")
	}
}
func TestCreateListRolesAndScratchVisibility(t *testing.T) {
	f := setup(t)
	ws := create(t, f)
	if ws.Name != "Workspace" || ws.RootPath != filepath.Join(f.home, "created") {
		t.Fatal(ws)
	}
	if st, e := os.Stat(ws.RootPath); e != nil || !st.IsDir() {
		t.Fatal("root directory not created", e)
	}
	role, e := f.repo.RoleOf(context.Background(), f.a.EffectiveUser, ws.ID)
	if e != nil || role == nil || *role != workspaces.Admin {
		t.Fatal(role, e)
	}
	w := call(f, "GET", "/api/v1/workspaces", "")
	var rows []map[string]any
	if e = json.Unmarshal(w.Body.Bytes(), &rows); e != nil || w.Code != 200 || len(rows) != 1 || rows[0]["my_role"] != "admin" || rows[0]["id"] != ws.ID {
		t.Fatal(w.Code, w.Body.String(), e)
	}
	f.as("bob")
	if w = call(f, "GET", "/api/v1/workspaces", ""); w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
	f.as("root")
	w = call(f, "GET", "/api/v1/workspaces", "")
	if e = json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 1 {
		t.Fatal("root user list must omit scratch", w.Body.String(), e)
	}
}
func TestSourceCreateValidationAndTildeOnlyAtCreate(t *testing.T) {
	f := setup(t)
	for _, body := range []string{`{"name":" ","root_path":"/fixture"}`, `{"name":"X","root_path":" "}`, `{"name":"X","root_path":"~someone/path"}`} {
		if w := call(f, "POST", "/api/v1/workspaces", body); w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	ws := decodeWorkspace(t, call(f, "POST", "/api/v1/workspaces", `["X"," ~/expanded "]`))
	if ws.RootPath != filepath.Join(f.home, "expanded") {
		t.Fatal(ws.RootPath)
	}
	ws = decodeWorkspace(t, call(f, "PATCH", "/api/v1/workspaces/"+ws.ID, `{"name":"","root_path":"~/literal"}`))
	if ws.Name != "" || ws.RootPath != "~/literal" {
		t.Fatal("update must retain source's literal path/name semantics", ws)
	}
	if _, e := os.Stat(filepath.Join(f.home, "literal")); !os.IsNotExist(e) {
		t.Fatal("PATCH invented mkdir/expansion")
	}
}
func TestStaticScratchAndMethodRouting(t *testing.T) {
	f := setup(t)
	f.as("root")
	for _, method := range []string{"PATCH", "DELETE"} {
		w := call(f, method, "/api/v1/workspaces/scratch", "not JSON")
		if w.Code != 409 || !strings.Contains(w.Body.String(), "system-owned") {
			t.Fatal(method, w.Code, w.Body.String())
		}
	}
	if w := call(f, "GET", "/api/v1/workspaces/missing", ""); w.Code != 405 || w.Header().Get("Allow") == "" {
		t.Fatal("source has no generic GET workspace route", w.Code)
	}
	if w := call(f, "GET", "/api/v1/workspaces/scratch", ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	head := call(f, "HEAD", "/api/v1/workspaces/scratch", "")
	if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal("HEAD behavior", head.Code, head.Body.String())
	}
	f.as("alice")
	if w := call(f, "GET", "/api/v1/workspaces/scratch", ""); w.Code != 403 {
		t.Fatal("scratch read needs Agents:View", w.Code)
	}
	if e := access.NewGrantsRepo(f.s).SetGrants(context.Background(), "alice", []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	if w := call(f, "GET", "/api/v1/workspaces/scratch", ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestUpdatePatchValidationBeforeWritesAndArchive(t *testing.T) {
	f := setup(t)
	ws := create(t, f)
	for _, body := range []string{`{"name":"Wrong","settings":{},"settings_patch":{}}`, `{"name":"Wrong","settings_patch":{"context":null}}`, `{"name":"Wrong","settings_patch":[]}`} {
		if w := call(f, "PATCH", "/api/v1/workspaces/"+ws.ID, body); w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
		got, e := f.repo.Get(context.Background(), ws.ID)
		if e != nil || got.Name != "Workspace" {
			t.Fatal("invalid patch partly wrote name", got, e)
		}
	}
	got := decodeWorkspace(t, call(f, "PATCH", "/api/v1/workspaces/"+ws.ID, `{"settings_patch":{"notes":"saved"}}`))
	if got.Settings.(map[string]any)["notes"] != "saved" {
		t.Fatal(got)
	}
	f.as("bob")
	if w := call(f, "DELETE", "/api/v1/workspaces/"+ws.ID, ""); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.as("alice")
	if w := call(f, "DELETE", "/api/v1/workspaces/"+ws.ID, ""); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	got, e := f.repo.Get(context.Background(), ws.ID)
	if e != nil || !got.Archived {
		t.Fatal("must soft archive, never delete", got, e)
	}
}
func TestMembershipFullReplacementRollbackAndExistence(t *testing.T) {
	f := setup(t)
	ws := create(t, f)
	path := "/api/v1/workspaces/" + ws.ID + "/members"
	w := call(f, "PUT", path, `{"members":[{"user_id":"alice","role":"admin"},{"user_id":"bob","role":{"viewer":null}}]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, body := range []string{`{"members":[{"user_id":"bob","role":"viewer"},{"user_id":"bob","role":"editor"}]}`, `{"members":[{"user_id":"missing","role":"viewer"}]}`} {
		if w = call(f, "PUT", path, body); w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
		members, e := f.repo.Members(context.Background(), ws.ID)
		if e != nil || len(members) != 2 {
			t.Fatal("failed membership edit lost old rows", members, e)
		}
	}
	f.as("bob")
	if w = call(f, "GET", path, ""); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.as("root")
	if w = call(f, "PUT", "/api/v1/workspaces/missing/members", `{"members":[]}`); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call(f, "PUT", "/api/v1/workspaces/scratch/members", `{"members":[]}`); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestScopedAndManagedCredentialsKeepIndependentBoundaries(t *testing.T) {
	f := setup(t)
	ws := create(t, f)
	f.a.Scope = &auth.SessionScope{SessionID: "S", Role: auth.Viewer}
	if w := call(f, "GET", "/api/v1/workspaces", ""); w.Code != 403 {
		t.Fatal("share escaped", w.Code)
	}
	f.a.Scope.OTPPending = true
	if w := call(f, "GET", "/api/v1/workspaces", ""); w.Code != 403 || !strings.Contains(w.Body.String(), "OTP") {
		t.Fatal(w.Code, w.Body.String())
	}
	f.as("alice")
	f.a.MCPOnly = true
	if w := call(f, "GET", "/api/v1/workspaces", ""); w.Code != 403 {
		t.Fatal("MCP escaped", w.Code)
	}
	f.as("root")
	sid := "managed"
	f.a.ManagedSessionID = &sid
	f.readonly = true
	if w := call(f, "PATCH", "/api/v1/workspaces/"+ws.ID, `{"name":"blocked"}`); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.readonly = false
	if w := call(f, "PATCH", "/api/v1/workspaces/"+ws.ID, `{"name":"root agent permitted"}`); w.Code != 200 {
		t.Fatal("source root role bypass remains for ordinary workspace writes", w.Code, w.Body.String())
	}
	if w := call(f, "PUT", "/api/v1/workspaces/"+ws.ID+"/members", `{`); w.Code != 403 || !strings.Contains(w.Body.String(), "administer Otto") {
		t.Fatal("membership mutation requires human before JSON", w.Code, w.Body.String())
	}
}
func TestJSONContractsBeforeHandlerGatesAndNoUnknownFields(t *testing.T) {
	f := setup(t)
	for _, body := range []string{`{}`, `{"name":"X"}`, `{"name":"X","name":"Y","root_path":"/fixture"}`} {
		if w := call(f, "POST", "/api/v1/workspaces", body); w.Code != 422 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	// Pinned serde_json151 classifies this invalid Unicode escape as syntax,
	// not data: source Axum returns400 before handler extraction completes.
	if w := call(f, "POST", "/api/v1/workspaces", `{"name":"\ud800","root_path":"/fixture"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "name: unexpected end of hex escape at line 1 column 16") {
		t.Fatal(w.Code, w.Body.String())
	}
	r := httptest.NewRequest("POST", "http://fixture/api/v1/workspaces", strings.NewReader(`{}`))
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != 415 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.as("root")
	r = httptest.NewRequest("PATCH", "http://fixture/api/v1/workspaces/%73cratch", strings.NewReader(`{`))
	w = httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != 415 {
		t.Fatal("encoded dynamic scratch must retain JSON extractor order", w.Code, w.Body.String())
	}
}
