package namethemeshttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/namethemesrepo"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestActualAgentsFeaturePolicyAndOwnerRootSeparation(t *testing.T) {
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "themes.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	u, e := identity.New(s).Create(ctx, "member", "fixture", "Member", false)
	if e != nil {
		t.Fatal(e)
	}
	root, e := identity.New(s).Create(ctx, "root", "fixture", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	current := auth.Context{RealUser: u, EffectiveUser: u}
	guardCalls := 0
	denied := false
	policy := NewPolicy(s, func(r *http.Request, a auth.Context, path string) error {
		guardCalls++
		if denied {
			return core.Error{Kind: core.Forbidden, Detail: "fixture host guard"}
		}
		return nil
	})
	repo := namethemesrepo.New(s)
	h, e := New(Options{Repo: repo, Resolve: func(*http.Request) (auth.Context, error) { return current, nil }, Policy: policy})
	if e != nil {
		t.Fatal(e)
	}
	w := request(h, "GET", "/api/v1/name-themes", "", "user")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	grants := access.NewGrantsRepo(s)
	if e = grants.SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	if w = request(h, "GET", "/api/v1/name-themes", "", "user"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = request(h, "POST", "/api/v1/name-themes", `{"label":"Family","names":[]}`, "user"); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = grants.SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	if w = request(h, "POST", "/api/v1/name-themes", `{"label":"Family","names":[]}`, "user"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	list, e := repo.ListForOwner(ctx, u.ID)
	if e != nil || len(list) != 1 {
		t.Fatal(list, e)
	}
	current = auth.Context{RealUser: root, EffectiveUser: root}
	if w = request(h, "DELETE", "/api/v1/name-themes/"+list[0].ID, "", "root"); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	denied = true
	if w = request(h, "GET", "/api/v1/name-themes", "", "root"); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if guardCalls < 6 {
		t.Fatal(guardCalls)
	}
	if e = policy.Authorize(httptest.NewRequest("GET", "/", nil), current, "/foreign"); e == nil {
		t.Fatal("foreign template accepted")
	}
	if NewPolicy(s, nil) != nil || NewPolicy(nil, func(*http.Request, auth.Context, string) error { return nil }) != nil {
		t.Fatal("missing guard/store accepted")
	}
}
func TestAuthenticationAndHostPolicyPrecedeJSONExtraction(t *testing.T) {
	h, repo, u, _ := fixture(t)
	guardErr := core.Error{Kind: core.Forbidden, Detail: "fixture deny"}
	for _, a := range []auth.Context{{}, {RealUser: u, EffectiveUser: u, MCPOnly: true}, {RealUser: u, EffectiveUser: u, Scope: &auth.SessionScope{SessionID: "s"}}, {RealUser: u, EffectiveUser: u, Scope: &auth.SessionScope{SessionID: "s", OTPPending: true}}} {
		testh, e := New(Options{Repo: repo, Resolve: func(*http.Request) (auth.Context, error) { return a, nil }, Policy: denyPolicy{guardErr}})
		if e != nil {
			t.Fatal(e)
		}
		w := request(testh, "POST", "/api/v1/name-themes", `bad json`, "user")
		if w.Code != 401 && w.Code != 403 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	_ = h
	testh, e := New(Options{Repo: repo, Resolve: func(*http.Request) (auth.Context, error) { return auth.Context{}, errors.New("fixture resolver") }, Policy: allowPolicy{}})
	if e != nil {
		t.Fatal(e)
	}
	if w := request(testh, "POST", "/api/v1/name-themes", "broken", "user"); w.Code != 500 {
		t.Fatal(w.Code, w.Body.String())
	}
}

type denyPolicy struct{ err error }

func (p denyPolicy) Authorize(*http.Request, auth.Context, string) error { return p.err }
