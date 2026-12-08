package accesshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type fixture struct {
	s           *state.Store
	h           *Handler
	root, alice identity.User
	token       map[string]string
	connection  string
	grants      *access.GrantsRepo
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "access.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	u := identity.New(s)
	root, e := u.Create(ctx, "root", "fixture", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	alice, e := u.Create(ctx, "alice", "fixture", "Alice", false)
	if e != nil {
		t.Fatal(e)
	}
	c, e := connectionsrepo.New(s).Create(ctx, connectionsrepo.NewConnection{Name: "private CH", Kind: connectionsrepo.Clickhouse, Params: json.RawMessage(`{}`), CreatedBy: root.ID})
	if e != nil {
		t.Fatal(e)
	}
	// New resources have a real trigger-created owner policy. Explicitly seed
	// this fixture's legacy state through the revisioned repository.
	rp := access.NewResourceAccessRepo(s)
	old, e := rp.GetPolicy(ctx, access.Connection, c.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = rp.PutPolicy(ctx, access.LegacyPolicy(access.Connection, c.ID), old.Revision, access.AccessActor{RealUserID: root.ID}); e != nil {
		t.Fatal(e)
	}
	tokens := auth.New(s)
	raw, _, e := tokens.IssueAPIToken(ctx, root.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	a, _, e := tokens.IssueAPIToken(ctx, alice.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	grants := access.NewGrantsRepo(s).WithCache(access.NewGrantCache())
	if e = grants.SetGrants(ctx, alice.ID, []access.Grant{{Feature: access.Connections, Capability: access.View}, {Feature: access.Database, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	h, e := New(Options{Store: s, Grants: grants, Resolve: func(r *http.Request) (auth.Context, error) {
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(r.Context(), header[7:])
	}, Guard: func(*http.Request, auth.Context, string) error { return nil }})
	if e != nil {
		t.Fatal(e)
	}
	return &fixture{s, h, root, alice, map[string]string{"root": raw, "alice": a}, c.ID, grants}
}
func (f *fixture) call(method, suffix, body, user string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1/access/connection/"+f.connection+suffix, strings.NewReader(body))
	if user != "" {
		r.Header.Set("Authorization", "Bearer "+f.token[user])
	}
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func TestCapabilitiesUsesRealPolicyCeilingsAndSelfIdentity(t *testing.T) {
	f := setup(t)
	w := f.call("GET", "/capabilities?child=DB&user_id="+f.root.ID, "", "alice")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var got EffectiveAccess
	if e := json.Unmarshal(w.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if got.UserID != f.alice.ID || got.Child == nil || *got.Child != "DB" || !got.Operations["db_query"].Allowed || got.Operations["shell"].Allowed || got.Operations["manage_access"].Allowed {
		t.Fatal(got)
	}
	if got.Operations["shell"].Reason != "legacy access requires edit" {
		t.Fatal(got.Operations["shell"])
	}
	if len(got.Operations) != len(access.OperationsFor(access.Connection)) {
		t.Fatal("fabricated/missing catalogue", got)
	}
}
func TestCapabilitiesBatchPreservesScopeOrderAndRedactsRuleIDs(t *testing.T) {
	f := setup(t)
	// Source's reader fixture has Database:View, yet an enforced explicit
	// db_query allow is usable: only legacy mode applies the Edit ceiling.
	if e := f.grants.SetGrants(context.Background(), f.alice.ID, []access.Grant{{Feature: access.Connections, Capability: access.View}, {Feature: access.Database, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	children := []string{"DB"}
	p := access.AccessPolicy{Kind: access.Connection, ResourceID: f.connection, Mode: access.Enforced, Rules: []access.AccessRule{{ID: "secret-admin-rule", SubjectKind: access.SubjectUser, SubjectID: f.alice.ID, Effect: access.Allow, Operations: []string{"discover", "db_query"}, Children: &children, GrantableOperations: []string{}}}}
	repo := access.NewResourceAccessRepo(f.s)
	old, e := repo.GetPolicy(context.Background(), access.Connection, f.connection)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.PutPolicy(context.Background(), p, old.Revision, access.AccessActor{RealUserID: f.root.ID}); e != nil {
		t.Fatal(e)
	}
	w := f.call("POST", "/capabilities/batch", `{"children":["DB","other","DB"]}`, "alice")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var got []EffectiveAccess
	if e := json.Unmarshal(w.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if len(got) != 3 || !got[0].Operations["db_query"].Allowed || got[1].Operations["db_query"].Allowed || !got[2].Operations["db_query"].Allowed {
		t.Fatal(got)
	}
	for _, v := range got {
		for _, d := range v.Operations {
			if len(d.MatchedRuleIDs) != 0 {
				t.Fatal("self rule identities leaked", v)
			}
		}
	}
	w = f.call("GET", "/capabilities?child=other", "", "alice")
	if w.Code != 200 {
		t.Fatal("parent discovery must use permitted child", w.Code, w.Body.String())
	}
	if denied := f.call("GET", "", "", "alice"); denied.Code != 403 {
		t.Fatal("enforced management must remain private", denied.Code, denied.Body.String())
	}
}
func TestCapabilitiesRootStillResolvesResourceAndDisabledIdentity(t *testing.T) {
	f := setup(t)
	f.connection = "missing"
	w := f.call("GET", "/capabilities", "", "root")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestCapabilitiesBatchLimitsBeforeResourceLookup(t *testing.T) {
	f := setup(t)
	f.connection = "missing"
	raw, _ := json.Marshal(map[string]any{"children": []string{strings.Repeat("💡", 1025)}})
	w := f.call("POST", "/capabilities/batch", string(raw), "root")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "at most 1000 children") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestWorkspaceCapabilitiesRetainViewerEditorAdminAndRoot(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	ws, e := workspaces.New(f.s).Create(ctx, "Private workspace", t.TempDir(), f.root.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.s.Writer.ExecContext(ctx, "UPDATE connections SET workspace_id=? WHERE id=?", ws.ID, f.connection); e != nil {
		t.Fatal(e)
	}
	for _, role := range []auth.Role{auth.Viewer, auth.Editor, auth.Admin} {
		if _, e = f.s.Writer.ExecContext(ctx, "INSERT INTO workspace_members(workspace_id,user_id,role)VALUES(?,?,?) ON CONFLICT(workspace_id,user_id)DO UPDATE SET role=excluded.role", ws.ID, f.alice.ID, string(role)); e != nil {
			t.Fatal(e)
		}
		w := f.call("GET", "/capabilities", "", "alice")
		if w.Code != 200 {
			t.Errorf("%s capability status %d %s", role, w.Code, w.Body.String())
		}
	}
	w := f.call("GET", "/capabilities", "", "root")
	if w.Code != 200 {
		t.Fatal("root workspace ceiling", w.Code, w.Body.String())
	}
}
