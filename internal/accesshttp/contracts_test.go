package accesshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
)

func TestDisabledRootCannotUseCapabilitiesAsBypass(t *testing.T) {
	f := setup(t)
	u := f.root
	u.Disabled = true
	f.h.o.Resolve = func(*http.Request) (auth.Context, error) { return auth.Context{RealUser: u, EffectiveUser: u}, nil }
	for _, tc := range []struct{ method, suffix, body string }{{"GET", "/capabilities", ""}, {"POST", "/capabilities/batch", `{"children":["DB"]}`}} {
		w := f.call(tc.method, tc.suffix, tc.body, "root")
		if w.Code != 403 || !strings.Contains(w.Body.String(), "account disabled") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
func TestTypedBodyExtractionBeforeManagementAndAdminHandlerRoot(t *testing.T) {
	f := setup(t)
	f.connection = "missing"
	for _, suffix := range []string{"", "/preview"} {
		method := "PUT"
		if suffix != "" {
			method = "POST"
		}
		w := f.call(method, suffix, `{"policy":false}`, "root")
		if w.Code != 422 {
			t.Fatal("typed body must precede nonexistent resource", method, w.Code, w.Body.String())
		}
	}
	if e := f.grants.SetGrants(context.Background(), f.alice.ID, []access.Grant{{Feature: access.Users, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	w := rawCall(f, "POST", "/api/v1/access/groups", `{"name":false}`, "alice")
	if w.Code != 422 {
		t.Fatal("typed JSON before handler root check", w.Code, w.Body.String())
	}
	w = rawCall(f, "POST", "/api/v1/access/groups", `{"name":"valid"}`, "alice")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "requires root") {
		t.Fatal(w.Code, w.Body.String())
	}
}

type validationFunc func(context.Context, access.AccessPolicy, string) error

func (f validationFunc) ValidateAccessPolicy(c context.Context, p access.AccessPolicy, u string) error {
	return f(c, p, u)
}
func TestEnforcedConnectionPreviewAndSaveUseNativePolicyValidator(t *testing.T) {
	f := setup(t)
	p, e := access.NewResourceAccessRepo(f.s).GetPolicy(context.Background(), access.Connection, f.connection)
	if e != nil {
		t.Fatal(e)
	}
	p.Mode = access.Enforced
	calls := 0
	f.h.o.DB = validationFunc(func(_ context.Context, got access.AccessPolicy, user string) error {
		calls++
		if got.ResourceID != f.connection || user != f.root.ID {
			t.Error(got, user)
		}
		return core.Error{Kind: core.Forbidden, Detail: "native credential privileges exceed candidate scope"}
	})
	body, _ := json.Marshal(map[string]any{"policy": p})
	w := f.call("POST", "/preview", string(body), "root")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "native credential privileges") {
		t.Fatal(w.Code, w.Body.String())
	}
	var preview AccessPreview
	_ = json.Unmarshal(w.Body.Bytes(), &preview)
	body, _ = json.Marshal(map[string]any{"policy": p, "preview_token": preview.Token})
	w = f.call("PUT", "", string(body), "root")
	if w.Code != 400 || calls != 2 {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
	stored, e := access.NewResourceAccessRepo(f.s).GetPolicy(context.Background(), access.Connection, f.connection)
	if e != nil || stored.Mode != access.Legacy {
		t.Fatal("failed validation published policy", stored, e)
	}
}
func TestScopeOnlyIsAgentBeforeHostGuard(t *testing.T) {
	f := setup(t)
	a := auth.Context{RealUser: f.root, EffectiveUser: f.root, Scope: &auth.SessionScope{}}
	f.h.o.Resolve = func(*http.Request) (auth.Context, error) { return a, nil }
	called := false
	f.h.o.Guard = func(r *http.Request, _ auth.Context, pattern string) error {
		called = true
		if !auth.RequestIsAgent(r.Context()) || auth.RootAuthority(r.Context(), f.root) {
			t.Error("share credential wrongly stamped as person/root", pattern)
		}
		return forbidden("source host credential-class denial")
	}
	w := rawCall(f, "POST", "/api/v1/access/groups", `not JSON`, "root")
	if w.Code != 403 || !called || !strings.Contains(w.Body.String(), "source host credential-class denial") {
		t.Fatal(w.Code, w.Body.String(), called)
	}
}
