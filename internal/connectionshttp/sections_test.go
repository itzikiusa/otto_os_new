package connectionshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectioncmd"
	"otto/internal/connectionsectionsrepo"
	"otto/internal/connectionsrepo"
	"strings"
	"testing"
)

type sectionsFixture struct {
	*fixture
	sections               *connectionsectionsrepo.Repo
	http                   http.Handler
	tokens                 *auth.Repo
	rootToken, memberToken string
}

func setupSections(t *testing.T) *sectionsFixture {
	t.Helper()
	f := setup(t)
	tokens := auth.New(f.s)
	ctx := context.Background()
	rt, _, e := tokens.IssueAPIToken(ctx, "root", nil)
	if e != nil {
		t.Fatal(e)
	}
	mt, _, e := tokens.IssueAPIToken(ctx, "other", nil)
	if e != nil {
		t.Fatal(e)
	}
	shared := f.h.(*handler)
	shared.o.Policy = NewPolicy(f.s)
	shared.o.Validate = connectioncmd.Validate
	shared.o.Resolve = func(r *http.Request) (auth.Context, error) {
		return tokens.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}
	repo := connectionsectionsrepo.New(f.s)
	h, e := NewSections(repo, f.h)
	if e != nil {
		t.Fatal(e)
	}
	return &sectionsFixture{f, repo, h, tokens, rt, mt}
}
func (f *sectionsFixture) call(t *testing.T, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.http.ServeHTTP(w, r)
	return w
}
func section(t *testing.T, w *httptest.ResponseRecorder) connectionsectionsrepo.Section {
	t.Helper()
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var s connectionsectionsrepo.Section
	if e := json.Unmarshal(w.Body.Bytes(), &s); e != nil {
		t.Fatal(e)
	}
	return s
}
func sectionsStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("got %d want %d: %s", w.Code, want, w.Body.String())
	}
}
func TestSectionsActualCRUDScopeCrossWorkspaceAndDeleteReferences(t *testing.T) {
	f := setupSections(t)
	ctx := context.Background()
	a := section(t, f.call(t, "POST", "/workspaces/w/connection-sections", f.rootToken, `{"name":"  Platform  ","scope":" db "}`))
	if a.Name != "Platform" || a.Scope != "db" {
		t.Fatal(a)
	}
	b := section(t, f.call(t, "POST", "/workspaces/w/connection-sections", f.rootToken, `{"name":"Child","parent_id":"`+a.ID+`"}`))
	if _, e := f.s.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('second','Second','/tmp','2026-01-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	c := section(t, f.call(t, "POST", "/workspaces/second/connection-sections", f.rootToken, `{"name":"Other","parent_id":"`+a.ID+`"}`))
	if c.ParentID == nil || *c.ParentID != a.ID {
		t.Fatal(c)
	}
	w := f.call(t, "GET", "/workspaces/w/connection-sections?scope=unknown", f.rootToken, "")
	sectionsStatus(t, w, 200)
	var rows []connectionsectionsrepo.Section
	if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 3 {
		t.Fatal(rows, e)
	}
	a = section(t, f.call(t, "PATCH", "/connection-sections/"+a.ID, f.rootToken, `{"name":"Renamed","scope":"ignored","parent_id":"missing"}`))
	if a.Scope != "db" || a.ParentID != nil {
		t.Fatal(a)
	}
	sectionsStatus(t, f.call(t, "POST", "/connection-sections/"+a.ID+"/move", f.rootToken, `{"parent_id":"`+b.ID+`"}`), 400)
	b = section(t, f.call(t, "POST", "/connection-sections/"+b.ID+"/move", f.rootToken, `{}`))
	if b.ParentID != nil {
		t.Fatal(b)
	}
	sectionsStatus(t, f.call(t, "POST", "/workspaces/w/connection-sections/reorder", f.rootToken, `{"ids":["`+b.ID+`","`+a.ID+`","`+c.ID+`"]}`), 204)
	conn, e := f.repo.Create(ctx, connectionsrepo.NewConnection{WorkspaceID: nil, Name: "private", Kind: connectionsrepo.SSH, Environment: connectionsrepo.Dev, Params: json.RawMessage(`{"host":"private"}`), SectionID: &a.ID, CreatedBy: "root"})
	if e != nil {
		t.Fatal(e)
	}
	sectionsStatus(t, f.call(t, "DELETE", "/connection-sections/"+a.ID, f.rootToken, ""), 204)
	got, e := f.repo.Get(ctx, conn.ID)
	if e != nil || got.SectionID != nil {
		t.Fatal(got, e)
	}
	if _, e = f.sections.Get(ctx, c.ID); e == nil {
		t.Fatal("descendant not cascaded")
	}
	if _, e = f.sections.Get(ctx, b.ID); e != nil {
		t.Fatal("moved top-level removed", e)
	}
}
func TestSectionsSourceFeatureHeadExtractorRoleAndMethods(t *testing.T) {
	f := setupSections(t)
	if _, e := f.s.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability)VALUES('other','connections','view');INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','other','viewer')`); e != nil {
		t.Fatal(e)
	}
	sectionsStatus(t, f.call(t, "GET", "/workspaces/w/connection-sections", f.memberToken, ""), 200)
	w := f.call(t, "HEAD", "/workspaces/w/connection-sections", f.memberToken, "")
	sectionsStatus(t, w, 403)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD body", w.Body.String())
	}
	sectionsStatus(t, f.call(t, "POST", "/workspaces/w/connection-sections", f.memberToken, `{invalid`), 403)
	if e := access.NewGrantsRepo(f.s).SetGrants(context.Background(), "other", []access.Grant{{Feature: access.Connections, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	sectionsStatus(t, f.call(t, "POST", "/workspaces/w/connection-sections", f.memberToken, `{invalid`), 400)
	sectionsStatus(t, f.call(t, "POST", "/workspaces/w/connection-sections", f.memberToken, `{"name":""}`), 403)
	for _, test := range []struct {
		method, path, body string
		want               int
	}{{"POST", "/workspaces/w/connection-sections", `{"name":""}`, 400}, {"POST", "/workspaces/w/connection-sections", `{"name":"N","scope":"DB"}`, 400}, {"PATCH", "/connection-sections/missing", `{invalid`, 400}, {"PATCH", "/connection-sections/missing", `{"name":"x"}`, 404}, {"GET", "/workspaces/w/connection-sections?scope=a&scope=b", "", 400}, {"POST", "/connection-sections/missing/move", `{}`, 404}, {"GET", "/connection-sections/missing", "", 405}, {"PUT", "/workspaces/w/connection-sections", "", 405}, {"GET", "/workspaces//connection-sections", "", 404}, {"POST", "/connection-sections/%FF/move", `{invalid`, 400}} {
		sectionsStatus(t, f.call(t, test.method, test.path, f.rootToken, test.body), test.want)
	}
	w = f.call(t, "HEAD", "/workspaces/w/connection-sections?scope=a&scope=b", f.rootToken, "")
	sectionsStatus(t, w, 400)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD query rejection body")
	}
	mcp, e := f.tokens.IssueMCPToken(context.Background(), "root", nil)
	if e != nil {
		t.Fatal(e)
	}
	sectionsStatus(t, f.call(t, "GET", "/workspaces/w/connection-sections", mcp, ""), 403)
}
func TestSectionsGlobalVisibilityOwnAndConnectionAncestors(t *testing.T) {
	f := setupSections(t)
	ctx := context.Background()
	if _, e := f.s.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability)VALUES('other','connections','view');INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','other','viewer');INSERT INTO workspaces(id,name,root_path,created_at)VALUES('second','Second','/tmp','2026-01-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	a, e := f.sections.Create(ctx, "second", nil, "Ancestor", "db", "root")
	if e != nil {
		t.Fatal(e)
	}
	b, e := f.sections.Create(ctx, "second", &a.ID, "Visible child", "db", "root")
	if e != nil {
		t.Fatal(e)
	}
	own, e := f.sections.Create(ctx, "second", nil, "Owned elsewhere", "connections", "other")
	if e != nil {
		t.Fatal(e)
	}
	hidden, e := f.sections.Create(ctx, "w", nil, "Hidden", "connections", "root")
	if e != nil {
		t.Fatal(e)
	}
	connection, e := f.repo.Create(ctx, connectionsrepo.NewConnection{WorkspaceID: nil, Name: "visible", Kind: connectionsrepo.SSH, Environment: connectionsrepo.Dev, Params: json.RawMessage(`{"host":"private"}`), SectionID: &b.ID, CreatedBy: "other"})
	if e != nil {
		t.Fatal(e)
	}
	// New native rows have a real enforced-empty ACL trigger: they cannot
	// disclose a section until delegated. Prove the actual list service is used.
	denied := f.call(t, "GET", "/workspaces/w/connection-sections", f.memberToken, "")
	sectionsStatus(t, denied, 200)
	var deniedRows []connectionsectionsrepo.Section
	if e = json.Unmarshal(denied.Body.Bytes(), &deniedRows); e != nil || len(deniedRows) != 1 || deniedRows[0].ID != own.ID {
		t.Fatal(deniedRows, e)
	}
	// Exercise source supported legacy rows (missing policy head) separately;
	// production native provisioning/ACL defaults remain untouched.
	if _, e = f.s.Writer.Exec(`DELETE FROM resource_access_policies WHERE resource_kind='connection' AND resource_id=?`, connection.ID); e != nil {
		t.Fatal(e)
	}
	w := f.call(t, "GET", "/workspaces/w/connection-sections?scope=db", f.memberToken, "")
	sectionsStatus(t, w, 200)
	var rows []connectionsectionsrepo.Section
	if e = json.Unmarshal(w.Body.Bytes(), &rows); e != nil {
		t.Fatal(e)
	}
	ids := map[string]bool{}
	for _, r := range rows {
		ids[r.ID] = true
	}
	if len(rows) != 3 || !ids[a.ID] || !ids[b.ID] || !ids[own.ID] || ids[hidden.ID] {
		t.Fatal(rows)
	}
	if _, e = f.s.Writer.Exec(`INSERT INTO settings(key,value_json)VALUES('connections.owner_private','true')`); e != nil {
		t.Fatal(e)
	}
	if _, e = f.s.Writer.Exec(`UPDATE connections SET created_by='root'`); e != nil {
		t.Fatal(e)
	}
	w = f.call(t, "GET", "/workspaces/w/connection-sections", f.memberToken, "")
	sectionsStatus(t, w, 200)
	if e = json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 1 || rows[0].ID != own.ID {
		t.Fatal(rows, e)
	}
}

func TestSectionsConstructorBorrowsExactConnectionHandlerAndRefusesForeignState(t *testing.T) {
	f := setupSections(t)
	if f.http.(*sectionsHandler).connections != f.h.(*handler) {
		t.Fatal("copied connection service/credential mutex")
	}
	other := setupSections(t)
	if _, e := NewSections(other.sections, f.h); e == nil {
		t.Fatal("foreign section state accepted")
	}
	if _, e := NewSections(f.sections, http.NotFoundHandler()); e == nil {
		t.Fatal("fabricated nonconnection handler accepted")
	}
	var typedNil *handler
	if _, e := NewSections(f.sections, typedNil); e == nil {
		t.Fatal("typednil actual handler accepted")
	}
}
