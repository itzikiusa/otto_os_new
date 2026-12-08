package bundledskillshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/bundledskills"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

type fixture struct {
	t        *testing.T
	s        *state.Store
	lib      *contextengine.Library
	svc      *bundledskills.Service
	h        *Handler
	tokens   *auth.Repo
	ids, raw map[string]string
	provider string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	f := &fixture{t: t, s: s, lib: contextengine.NewLibrary(t.TempDir()), tokens: auth.New(s), ids: map[string]string{}, raw: map[string]string{}, provider: t.TempDir()}
	for _, v := range []struct {
		id   string
		root bool
		cap  access.Capability
	}{{"root", true, access.Admin}, {"reader", false, access.View}, {"editor", false, access.Edit}, {"admin", false, access.Admin}} {
		u, e := identity.New(s).Create(ctx, v.id, "fixture", v.id, v.root)
		if e != nil {
			t.Fatal(e)
		}
		f.ids[v.id] = u.ID
		if e = access.NewGrantsRepo(s).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Skills, Capability: v.cap}}); e != nil {
			t.Fatal(e)
		}
		raw, _, e := f.tokens.IssueAPIToken(ctx, u.ID, nil)
		if e != nil {
			t.Fatal(e)
		}
		f.raw[v.id] = raw
	}
	f.svc, e = bundledskills.New(f.lib, []string{f.provider})
	if e != nil {
		t.Fatal(e)
	}
	guard := func(r *http.Request, a auth.Context, _ string) error {
		if (a.ManagedSessionID != nil || a.MCPSessionID != nil) && r.Method != "GET" && r.Method != "HEAD" {
			return core.Error{Kind: core.Forbidden, Detail: "private fixture has no managed-session runtime"}
		}
		return nil
	}
	f.h, e = New(Options{Service: f.svc, Resolve: func(r *http.Request) (auth.Context, error) {
		s := r.Header.Get("Authorization")
		if !strings.HasPrefix(s, "Bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return f.tokens.Authenticate(r.Context(), s[7:])
	}, Policy: NewPolicy(s, guard)})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *fixture) call(method, path, user, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if user != "" {
		r.Header.Set("Authorization", "Bearer "+f.raw[user])
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func code(t *testing.T, w *httptest.ResponseRecorder, n int) {
	t.Helper()
	if w.Code != n {
		t.Fatalf("%d want%d %s", w.Code, n, w.Body.String())
	}
}
func TestCatalogActualTokensGrantsDriftContentAndRootInstall(t *testing.T) {
	f := setup(t)
	p := "/api/v1/library/bundled"
	code(t, f.call("GET", p, "", ""), 401)
	w := f.call("GET", p, "reader", "")
	code(t, w, 200)
	var list []bundledskills.View
	if e := json.Unmarshal(w.Body.Bytes(), &list); e != nil || len(list) == 0 {
		t.Fatal(list, e)
	}
	if list[0].State != "not_installed" || list[0].InstalledVersion != nil {
		t.Fatal(list[0])
	}
	code(t, f.call("HEAD", p, "reader", ""), 403)
	w = f.call("HEAD", p, "editor", "")
	code(t, w, 200)
	if w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal(w.Header(), w.Body.String())
	}
	w = f.call("GET", p+"/grill", "reader", "")
	code(t, w, 200)
	if !strings.Contains(w.Body.String(), "references/") {
		t.Fatal(w.Body.String())
	}
	code(t, f.call("POST", p+"/grill/install", "reader", ""), 403)
	code(t, f.call("POST", p+"/grill/install", "editor", ""), 403)
	code(t, f.call("POST", p+"/grill/install", "admin", ""), 403)
	w = f.call("POST", p+"/grill/install", "root", "ignored request body")
	code(t, w, 200)
	for _, root := range []string{filepath.Join(f.lib.Root, "skills"), f.provider} {
		if _, e := os.Stat(filepath.Join(root, "grill/SKILL.md")); e != nil {
			t.Fatal(e)
		}
	}
	var r bundledskills.InstallResult
	if e := json.Unmarshal(w.Body.Bytes(), &r); e != nil || !r.Installed || r.BackedUp || r.BackupPath != nil {
		t.Fatal(r, e)
	}
	w = f.call("GET", p, "reader", "")
	code(t, w, 200)
	if !strings.Contains(w.Body.String(), `"state":"up_to_date"`) {
		t.Fatal(w.Body.String())
	}
	w = f.call("POST", p+"/grill/install?backup=true", "root", "")
	code(t, w, 200)
	if e := json.Unmarshal(w.Body.Bytes(), &r); e != nil || !r.BackedUp || r.BackupPath == nil {
		t.Fatal(r, e)
	}
	b, e := os.ReadFile(filepath.Join(*r.BackupPath, "SKILL.md"))
	if e != nil || len(b) == 0 {
		t.Fatal(e)
	}
}
func TestQueryPathStaticPrecedenceAndNoIOBeforeFailures(t *testing.T) {
	f := setup(t)
	p := "/api/v1/library/bundled"
	for _, q := range []string{"backup=1", "backup=true&backup=false", "backup=TRUE"} {
		w := f.call("POST", p+"/grill/install?"+q, "root", "")
		code(t, w, 400)
	}
	if _, e := os.Stat(filepath.Join(f.lib.Root, "skills")); !os.IsNotExist(e) {
		t.Fatal("queryfailurewrote", e)
	}
	code(t, f.call("POST", p+"/../install", "root", ""), 404)
	code(t, f.call("POST", p+"/a%2Fb/install", "root", ""), 404)
	code(t, f.call("GET", p+"/install-all", "root", ""), 405)
	code(t, f.call("POST", p+"/install-all?category=does-not-exist;not-a-separator", "root", ""), 200)
	w := f.call("POST", p+"/install-all?category=a&category=b", "root", "")
	code(t, w, 400)
	w = f.call("POST", p+"/grill/install?backup=1&backup=true", "root", "")
	code(t, w, 400)
	if !strings.Contains(w.Body.String(), "backup: provided string was not `true` or `false`") {
		t.Fatal(w.Body.String())
	}
	code(t, f.call("GET", p+"/missing", "root", ""), 404)
	code(t, f.call("GET", p+"/a%FF", "root", ""), 400)
}
func TestBulkUsesActualProviderOwnershipAndSourceJSONShape(t *testing.T) {
	f := setup(t)
	p := "/api/v1/library/bundled"
	d := filepath.Join(f.provider, "grill")
	if e := os.MkdirAll(d, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte("user-owned"), 0600); e != nil {
		t.Fatal(e)
	}
	w := f.call("POST", p+"/grill/install", "root", "")
	code(t, w, 200)
	if !strings.Contains(w.Body.String(), `"user_owned":[`) {
		t.Fatal(w.Body.String())
	}
	b, e := os.ReadFile(filepath.Join(d, "SKILL.md"))
	if e != nil || string(b) != "user-owned" {
		t.Fatal(string(b), e)
	}
	w = f.call("POST", p+"/install-all?category=unknown", "root", "")
	code(t, w, 200)
	if w.Body.String() != `{"installed":[],"backed_up":[],"skipped":[],"failed":[],"user_owned":[]}` {
		t.Fatal(w.Body.String())
	}
	raw, e := f.tokens.IssueMCPToken(context.Background(), f.ids["root"], nil)
	if e != nil {
		t.Fatal(e)
	}
	f.raw["mcp"] = raw
	w = f.call("HEAD", p, "mcp", "")
	code(t, w, 403)
	if w.Body.Len() != 0 {
		t.Fatal(w.Body.String())
	}
}
