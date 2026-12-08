package producthttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/issues"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

type fixture struct {
	credentials *secrets.FileStore
	h           *Handler
	store       *state.Store
	repo        *productrepo.Repository
	service     *product.Service
	tokens      map[string]string
}

func privateFixture(t *testing.T) fixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, e := featureTemplate.Clone(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		`INSERT INTO users(id,username,password_hash,created_at)VALUES('alice','alice','','2026-10-01T00:00:00Z'),('bob','bob','','2026-10-01T00:00:00Z'),('view','view','','2026-10-01T00:00:00Z')`,
		`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('ws','ws','/private','2026-10-01T00:00:00Z'),('other','other','/private','2026-10-01T00:00:00Z')`,
		`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('ws','alice','editor'),('ws','view','viewer'),('other','bob','editor')`,
		`INSERT INTO product_stories(id,workspace_id,source_kind,account_id,source_key,title,url,created_by,created_at,updated_at)VALUES('ours','ws','draft','','ours','Owned','','alice','2026-10-01T00:00:00Z','2026-10-01T00:00:00Z'),('theirs','other','draft','','theirs','Other','','bob','2026-10-01T00:00:00Z','2026-10-01T00:00:00Z')`,
	} {
		if _, e = db.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	repo := productrepo.New(db)
	secretStore := secrets.NewFileStore(filepath.Join(dir, "secrets"))
	svc, e := product.NewService(repo, issues.NewRepository(db), secretStore)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { svc.Close(context.Background()) })
	authRepo := auth.New(db)
	tokens := map[string]string{}
	grants := access.NewGrantsRepo(db)
	for _, id := range []string{"alice", "bob", "view"} {
		tokens[id], e = authRepo.Issue(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		cap := access.Admin
		if id == "view" {
			cap = access.View
		}
		if e = grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Product, Capability: cap}}); e != nil {
			t.Fatal(e)
		}
	}
	h, e := New(Options{Store: db, Repository: repo, Service: svc, Resolve: func(r *http.Request) (auth.Context, error) {
		return authRepo.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(r *http.Request, a auth.Context, _ string) error {
		need := access.Edit
		if r.Method == "GET" {
			need = access.View
		}
		return grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Product, need, "product feature denied")
	}})
	if e != nil {
		t.Fatal(e)
	}
	return fixture{credentials: secretStore, h: h, store: db, repo: repo, service: svc, tokens: tokens}
}
func (f fixture) req(t *testing.T, who, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, nil)
	if who != "" {
		r.Header.Set("Authorization", "Bearer "+f.tokens[who])
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func TestProductGlobalLibraryReturnsOnlyViewerAuthorizedStories(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	const library = "/api/v1/workspaces/ws/product/stories"
	assertLibrary := func(user, path string, expected ...string) {
		t.Helper()
		w := f.req(t, user, "GET", path)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var rows []productrepo.ProductStory
		if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != len(expected) {
			t.Fatal(w.Code, w.Body.String(), e)
		}
		seen := make(map[string]bool, len(rows))
		for _, row := range rows {
			seen[row.ID] = true
		}
		for _, id := range expected {
			if !seen[id] {
				t.Fatalf("story %q missing from %s", id, w.Body.String())
			}
		}
	}
	assertLibrary("view", library, "ours")
	for _, path := range []string{"/api/v1/workspaces/other/product/stories", "/api/v1/product/stories/theirs"} {
		if w := f.req(t, "view", "GET", path); w.Code != 403 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if _, e := f.store.Writer.Exec(`UPDATE workspace_members SET role='admin' WHERE workspace_id='ws' AND user_id='alice'`); e != nil {
		t.Fatal(e)
	}
	assertLibrary("alice", library, "ours")
	if _, e := f.store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES ('other','view','viewer')`); e != nil {
		t.Fatal(e)
	}
	assertLibrary("view", library, "ours", "theirs")
	if _, e := f.store.Writer.Exec(`DELETE FROM workspace_members WHERE workspace_id='other' AND user_id='view'`); e != nil {
		t.Fatal(e)
	}
	assertLibrary("view", library, "ours")
	if _, e := f.store.Writer.Exec(`UPDATE users SET is_root=1 WHERE id='alice'`); e != nil {
		t.Fatal(e)
	}
	assertLibrary("alice", library, "ours", "theirs")
}
func TestSourceProductFlatItemResolvesActualWorkspace(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	for _, c := range []struct {
		who, id string
		status  int
	}{{"alice", "ours", 200}, {"alice", "theirs", 403}, {"bob", "theirs", 200}, {"view", "ours", 200}, {"alice", "missing", 404}} {
		w := f.req(t, c.who, "GET", "/api/v1/product/stories/"+c.id)
		if w.Code != c.status {
			t.Errorf("%+v: %d %s", c, w.Code, w.Body.String())
		}
	}
}
func TestSourceProductMethodFallbackAuthenticatesAndGuardsBefore405(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	for _, c := range []struct {
		who    string
		status int
	}{{"", 401}, {"view", 403}, {"alice", 405}} {
		w := f.req(t, c.who, "PUT", "/api/v1/product/stories/ours")
		if w.Code != c.status {
			t.Errorf("%+v: %d %s", c, w.Code, w.Body.String())
		}
	}
	if w := f.req(t, "alice", "HEAD", "/api/v1/product/stories/ours"); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.req(t, "view", "HEAD", "/api/v1/product/stories/ours"); w.Code != 403 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestProductHTTPRequiresExactBorrowedRepository(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	o := f.h.o
	o.Repository = productrepo.New(f.store)
	if h, e := New(o); e == nil || h != nil {
		t.Fatal("different repository accepted", h, e)
	}
	o = f.h.o
	o.Resolve = nil
	if h, e := New(o); e == nil || h != nil {
		t.Fatal(h, e)
	}
}
