package connectionshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/identity"
	"strings"
	"testing"
)

func TestActualSharedPolicyDoesNotSubstituteAllowAll(t *testing.T) {
	f := setup(t)
	p := NewPolicy(f.s)
	if p == nil {
		t.Fatal("missing policy")
	}
	var e error
	f.h, e = New(Options{Repo: f.repo, Secrets: f.secret, Policy: p, Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Validate: func(connectionsrepo.ConnectionKind, json.RawMessage, bool) error { return nil }})
	if e != nil {
		t.Fatal(e)
	}
	c := create(t, f)
	policy, e := access.NewResourceAccessRepo(f.s).GetPolicy(context.Background(), access.Connection, c.ID)
	if e != nil || policy.Mode != access.Enforced || len(policy.Rules) == 0 {
		t.Fatal("owner policy not initialized", e)
	}
	f.a.EffectiveUser = identity.User{ID: "other"}
	f.a.RealUser = f.a.EffectiveUser
	w := req(t, f, "GET", "/workspaces/w/connections", "")
	if w.Code != 403 {
		t.Fatal("feature absent not denied", w.Code, w.Body.String())
	}
	_, e = f.s.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability)VALUES('other','connections','view');INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','other','viewer')`)
	if e != nil {
		t.Fatal(e)
	}
	w = req(t, f, "GET", "/workspaces/w/connections", "")
	if w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal("governed resource visible to ungranted user", w.Code, w.Body.String())
	}
	private, e := p.OwnerPrivate(context.Background())
	if e != nil || private {
		t.Fatal("owner-private default", e)
	}
	_, e = f.s.Writer.Exec(`INSERT INTO settings(key,value_json)VALUES('connections.owner_private','true')`)
	if e != nil {
		t.Fatal(e)
	}
	private, e = p.OwnerPrivate(context.Background())
	if e != nil || !private {
		t.Fatal("owner-private not current", e)
	}
}

// Source feature_guard and connection access gates retain database root identity;
// RequestCredential withholds only explicit require_root/root_authority gates.
func TestSharedPolicyPreservesRootIdentityDespiteWithheldConsent(t *testing.T) {
	f := setup(t)
	p := NewPolicy(f.s)
	ctx := auth.WithRequestCredential(context.Background(), auth.RequestCredential{RootWithheld: true})
	if e := p.Feature(ctx, f.a, "admin"); e != nil {
		t.Fatal("source root feature bypass lost", e)
	}
	if e := p.Workspace(ctx, f.a, "w", auth.Admin); e != nil {
		t.Fatal("source root workspace role lost", e)
	}
	c := create(t, f)
	if e := p.InitializeOwner(ctx, f.a, c, ownerOperations); e != nil {
		t.Fatal(e)
	}
	if e := p.Authorize(ctx, f.a, c, "configure"); e != nil {
		t.Fatal("source resource root identity lost", e)
	}
}

func TestDirectNativeRootChecksKeepSourceCredentialSemantics(t *testing.T) {
	f := setup(t)
	invoke := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: true, RootWithheld: true}))
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		return w
	}
	c := conn(t, invoke("POST", "/workspaces/w/connections", `{"name":"Root fixture","kind":"ssh","params":{"host":"fixture.invalid"}}`))
	f.p.enforced = true
	w := invoke("PATCH", "/connections/"+c.ID, `{"name":"Changed","kind":"ssh","params":{"host":"other.invalid"}}`)
	if w.Code != 200 {
		t.Fatal("native root configure incorrectly withheld", w.Code, w.Body.String())
	}
	w = invoke("POST", "/connections/"+c.ID+"/open", `{"workspace_id":"w"}`)
	if w.Code != 500 || !strings.Contains(w.Body.String(), "runtime is not configured") {
		t.Fatal("root open should reach absent engine", w.Code, w.Body.String())
	}
	w = invoke("POST", "/connections/unsaved/test", `{"workspace_id":"w","kind":"ssh","params":{"host":"fixture.invalid"}}`)
	if w.Code != 500 || !strings.Contains(w.Body.String(), "runtime is not configured") {
		t.Fatal("native root unsaved probe incorrectly withheld", w.Code, w.Body.String())
	}
	f.p.enforced = false
	f.p.private = true
	if _, e := f.s.Writer.Exec(`UPDATE connections SET created_by='other' WHERE id=?`, c.ID); e != nil {
		t.Fatal(e)
	}
	w = invoke("GET", "/workspaces/w/connections", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), c.ID) {
		t.Fatal("root owner-private bypass withheld", w.Code, w.Body.String())
	}
}
