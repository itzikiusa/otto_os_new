package browserhttp

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/browser"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/netguard"
	"otto/internal/sqlast"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type testSecrets struct {
	m     map[string]string
	reads int
}

func (s *testSecrets) Get(k string) (string, bool, error) {
	s.reads++
	v, ok := s.m[k]
	return v, ok, nil
}
func (s *testSecrets) Put(k, v string) error { s.m[k] = v; return nil }
func (s *testSecrets) Delete(k string) error { delete(s.m, k); return nil }

type privateResolver struct{}

func (privateResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
}

// Protocol fixture only: actual parser differential execution remains root-owned.
type testParser struct{}

func (testParser) ExtractHTML(context.Context, string) (sqlast.HTMLExtract, error) {
	return sqlast.HTMLExtract{Title: "Fixture", Markdown: "x"}, nil
}
func (testParser) SelectHTML(_ context.Context, s, selector string) ([]sqlast.HTMLMatch, error) {
	if selector == "[" {
		return nil, &sqlast.HTMLSelectorError{Message: `bad selector "[": EndOfLine`}
	}
	if s == "" {
		return []sqlast.HTMLMatch{}, nil
	}
	return []sqlast.HTMLMatch{{Selector: selector, OuterHTML: "<p>x</p>", Text: "x"}}, nil
}
func (testParser) CheckHTMLSelector(_ context.Context, s string) error {
	if s == "[" {
		return &sqlast.HTMLSelectorError{Message: `invalid CSS selector "[": EndOfLine`}
	}
	return nil
}
func (testParser) MarkdownHTML(context.Context, string) (string, error) { return "x", nil }

type testPolicy struct {
	store      *state.Store
	denied     bool
	workspaces []string
}

func (p *testPolicy) Authorize(*http.Request, auth.Context, string) error {
	if p.denied {
		return core.Error{Kind: core.Forbidden, Detail: "managed request denied"}
	}
	return nil
}
func (p *testPolicy) Workspace(ctx context.Context, a auth.Context, w string, r auth.Role) error {
	p.workspaces = append(p.workspaces, w)
	if w == "other" {
		return core.Error{Kind: core.Forbidden, Detail: "not a member of this workspace"}
	}
	return access.NewRoleChecker(p.store).Check(ctx, a.EffectiveUser, w, r)
}

type fixture struct {
	h       *Handler
	store   *state.Store
	secrets *testSecrets
	actor   *auth.Context
	policy  *testPolicy
	hits    *atomic.Int32
}

func setup(t *testing.T) fixture { return setupWithParser(t, testParser{}) }
func setupWithParser(t *testing.T, parser sqlast.HTMLParser) fixture {
	t.Helper()
	store, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	bus, _ := events.NewBus(64)
	t.Cleanup(func() { bus.Close() })
	ss := &testSecrets{m: map[string]string{}}
	actor := &auth.Context{EffectiveUser: identity.User{ID: "root", IsRoot: true}}
	policy := &testPolicy{store: store}
	hits := new(atomic.Int32)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "<p>x</p>")
	}))
	t.Cleanup(peer.Close)
	guard := &netguard.Guard{Resolver: privateResolver{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, DialContext: func(ctx context.Context, n, a string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, n, peer.Listener.Addr().String())
	}}
	reader, e := browser.NewPlainReader(browser.PlainReaderOptions{Guard: guard, Parser: parser})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { reader.Close() })
	h, e := NewReaderRoutes(Options{Store: store, Secrets: ss, Events: bus, Resolve: func(*http.Request) (auth.Context, error) { return *actor, nil }, Policy: policy, Reader: reader, Parser: parser, Guard: guard})
	if e != nil {
		t.Fatal(e)
	}
	return fixture{h, store, ss, actor, policy, hits}
}
func call(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestCredentialHTTPSourceShapesAndHumanRevealBeforeLookup(t *testing.T) {
	f := setup(t)
	w := call(f.h, "POST", "/api/v1/workspaces/w/browser/credentials", `{"domain":" EXAMPLE.COM.. ","username":" alice ","password":"secret"}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), "password") {
		t.Fatal(w.Code, w.Body.String())
	}
	var c browser.Credential
	json.Unmarshal(w.Body.Bytes(), &c)
	w = call(f.h, "GET", "/api/v1/workspaces/w/browser/credentials", "")
	if w.Code != 200 || f.secrets.reads != 0 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal(w.Code, w.Body.String())
	}
	sid := "managed"
	f.actor.ManagedSessionID = &sid
	w = call(f.h, "POST", "/api/v1/browser/credentials/missing/reveal", `{"confirm":true}`)
	if w.Code != 403 || f.secrets.reads != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.actor.ManagedSessionID = nil
	w = call(f.h, "POST", "/api/v1/browser/credentials/"+c.ID+"/reveal", `{}`)
	if w.Code != 400 || f.secrets.reads != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f.h, "POST", "/api/v1/browser/credentials/"+c.ID+"/reveal", `{"confirm":true}`)
	if w.Code != 200 || w.Body.String() != `{"password":"secret"}` || f.secrets.reads != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestTabHTTPValidationBeforeMutationAndLoadedWorkspace(t *testing.T) {
	f := setup(t)
	w := call(f.h, "POST", "/api/v1/workspaces/w/browser/tabs", `{"url":" https://example.com "}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var tab browser.Tab
	json.Unmarshal(w.Body.Bytes(), &tab)
	w = call(f.h, "PATCH", "/api/v1/browser/tabs/"+tab.ID, `{"mode":"bogus","url":"http://fixture.test/"}`)
	if w.Code != 400 || f.hits.Load() != 0 {
		t.Fatal(w.Code, f.hits.Load())
	}
	repo, _ := browser.NewTabsRepo(f.store)
	got, _, _ := repo.Get(context.Background(), tab.ID)
	if got.URL != tab.URL || got.Mode != "reader" {
		t.Fatal(got)
	}
	other, e := repo.Create(context.Background(), browser.NewTab{WorkspaceID: "other", URL: "https://example.com"})
	if e != nil {
		t.Fatal(e)
	}
	w = call(f.h, "PATCH", "/api/v1/browser/tabs/"+other.ID, `{"title":"cannot"}`)
	if w.Code != 403 || f.policy.workspaces[len(f.policy.workspaces)-1] != "other" {
		t.Fatal(w.Code, f.policy.workspaces)
	}
	w = call(f.h, "PATCH", "/api/v1/browser/tabs/"+tab.ID, `{"url":"http://fixture.test/"}`)
	if w.Code != 200 || f.hits.Load() != 1 {
		t.Fatal(w.Code, w.Body.String(), f.hits.Load())
	}
}
func TestReaderHTTPSelectorBeforeNavigationAndCacheProjection(t *testing.T) {
	f := setup(t)
	w := call(f.h, "GET", "/api/v1/workspaces/w/browser/query?url=http://fixture.test/&selector=%5B", "")
	if w.Code != 400 || f.hits.Load() != 0 {
		t.Fatal(w.Code, w.Body.String(), f.hits.Load())
	}
	w = call(f.h, "GET", "/api/v1/workspaces/w/browser/page?url=http://fixture.test/&include_html=false", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"html":""`) || !strings.Contains(w.Body.String(), `"degraded":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f.h, "GET", "/api/v1/workspaces/w/browser/query?url=http://fixture.test/&selector=p", "")
	if w.Code != 200 || f.hits.Load() != 1 {
		t.Fatal(w.Code, w.Body.String(), f.hits.Load())
	}
	for _, path := range []string{"login", "summarize", "vault-save", "ask"} {
		w = call(f.h, "POST", "/api/v1/workspaces/w/browser/"+path, `{}`)
		if w.Code != 404 {
			t.Fatal("unimplemented binding claimed", path, w.Code)
		}
	}
}
func TestReaderHTTPAdmissionAndExtraction(t *testing.T) {
	f := setup(t)
	f.actor.Scope = &auth.SessionScope{}
	w := call(f.h, "POST", "/api/v1/workspaces/w/browser/credentials", `{`)
	if w.Code != 403 || len(f.secrets.m) != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.actor.Scope = nil
	f.policy.denied = true
	w = call(f.h, "POST", "/api/v1/workspaces/w/browser/credentials", `{`)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	f.policy.denied = false
	w = call(f.h, "POST", "/api/v1/workspaces/w/browser/tabs", `{"url":"https://example.com","url":"https://other.com"}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f.h, "GET", "/api/v1/workspaces/w/browser/page?url=x&url=y", "")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f.h, "POST", "/api/v1/browser/tabs/missing", `{}`)
	if w.Code != 405 {
		t.Fatal(w.Code)
	}

}

func TestAnnotationHTTPDefaultsOwnershipEventsAndSurvival(t *testing.T) {
	f := setup(t)
	sub := f.h.o.Events.Subscribe()
	defer sub.Close()
	w := call(f.h, "POST", "/api/v1/workspaces/w/browser/tabs", `{"url":"about:blank"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var tab browser.Tab
	json.Unmarshal(w.Body.Bytes(), &tab)
	event, e := sub.TryRecv()
	if e != nil || event.TypeName() != "browser_tab_updated" {
		t.Fatal(event, e)
	}
	body := `{"url":"not-a-url","selector":"[","tab_id":"` + tab.ID + `"}`
	w = call(f.h, "POST", "/api/v1/workspaces/w/browser/annotations", body)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var mark browser.Annotation
	json.Unmarshal(w.Body.Bytes(), &mark)
	if mark.Color != "yellow" || mark.Excerpt != "" || mark.Comment != "" || mark.Text != "" || mark.URL != "not-a-url" || mark.Selector != "[" {
		t.Fatal(mark)
	}
	event, e = sub.TryRecv()
	if e != nil || event.TypeName() != "browser_annotation_added" {
		t.Fatal(event, e)
	}
	w = call(f.h, "POST", "/api/v1/workspaces/other/browser/annotations", body)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	// Same authorized workspace can only attach a tab actually in that workspace.
	w = call(f.h, "POST", "/api/v1/workspaces/new/browser/annotations", body)
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f.h, "PATCH", "/api/v1/browser/annotations/"+mark.ID, `{"comment":"note","selector":"changed"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var updated browser.Annotation
	json.Unmarshal(w.Body.Bytes(), &updated)
	if updated.Comment != "note" || updated.Selector != "[" {
		t.Fatal(updated)
	}
	if _, e = sub.TryRecv(); e == nil {
		t.Fatal("annotation patch invented an event")
	}
	w = call(f.h, "DELETE", "/api/v1/browser/tabs/"+tab.ID, "")
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
	w = call(f.h, "GET", "/api/v1/workspaces/w/browser/annotations?url=not-a-url", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var marks []browser.Annotation
	json.Unmarshal(w.Body.Bytes(), &marks)
	if len(marks) != 1 || marks[0].ID != mark.ID {
		t.Fatal(marks)
	}
	w = call(f.h, "DELETE", "/api/v1/browser/annotations/"+mark.ID, "")
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
	w = call(f.h, "GET", "/api/v1/workspaces/w/browser/annotations", "")
	if w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestHTTPActualFeatureAndWorkspaceAxes(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	_, e := f.store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('member','member','fixture','Member',0,'2026-01-01T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','W','/fixture','2026-01-01T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','member','viewer')`)
	if e != nil {
		t.Fatal(e)
	}
	f.actor.EffectiveUser = identity.User{ID: "member"}
	w := call(f.h, "GET", "/api/v1/workspaces/w/browser/tabs", "")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "requires browser:view") {
		t.Fatal(w.Code, w.Body.String())
	}
	grants := access.NewGrantsRepo(f.store)
	if e = grants.SetGrants(ctx, "member", []access.Grant{{Feature: access.Browser, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	w = call(f.h, "GET", "/api/v1/workspaces/w/browser/tabs", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f.h, "GET", "/api/v1/workspaces/w/browser/credentials", "")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "requires browser:edit") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = grants.SetGrants(ctx, "member", []access.Grant{{Feature: access.Browser, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	w = call(f.h, "GET", "/api/v1/workspaces/w/browser/credentials", "")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "requires at least editor role") {
		t.Fatal(w.Code, w.Body.String())
	}
	_, e = f.store.Writer.Exec(`UPDATE workspace_members SET role='editor' WHERE workspace_id='w' AND user_id='member'`)
	if e != nil {
		t.Fatal(e)
	}
	w = call(f.h, "GET", "/api/v1/workspaces/w/browser/credentials", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestHTTPRotationDeleteHeadAndExtractionOrder(t *testing.T) {
	f := setup(t)
	w := call(f.h, "POST", "/api/v1/workspaces/w/browser/credentials", `["a.com","alice","initial",false,""]`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var row browser.Credential
	json.Unmarshal(w.Body.Bytes(), &row)
	w = call(f.h, "PATCH", "/api/v1/browser/credentials/"+row.ID, `{"password":"new","username":"  "}`)
	if w.Code != 200 || f.secrets.m[row.KeychainRef] != "new" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(f.h, "HEAD", "/api/v1/workspaces/w/browser/credentials", "")
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "0" {
		t.Fatal(w.Code, w.Body.String(), w.Header())
	}
	w = call(f.h, "DELETE", "/api/v1/browser/credentials/"+row.ID, "")
	if w.Code != 204 || len(f.secrets.m) != 0 {
		t.Fatal(w.Code, f.secrets.m)
	}
	// JSON extraction precedes loaded-row/role, central admission precedes both.
	w = call(f.h, "PATCH", "/api/v1/browser/credentials/missing", `{`)
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, q := range []string{"url=x&url=y", "selector=p", "url=x&selector=p&selector=a"} {
		w = call(f.h, "GET", "/api/v1/workspaces/w/browser/query?"+q, "")
		if w.Code != 400 {
			t.Fatal(q, w.Code, w.Body.String())
		}
	}
	w = call(f.h, "GET", "/api/v1/browser/tabs/%FF", "")
	if w.Code != 405 {
		t.Fatal(w.Code)
	} // method selection before Path extraction
	w = call(f.h, "PATCH", "/api/v1/browser/tabs/%FF", `{}`)
	if w.Code != 400 || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatal(w.Code, w.Body.String())
	}
}
