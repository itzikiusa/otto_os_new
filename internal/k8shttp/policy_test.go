package k8shttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func policyStore(t *testing.T) *state.Store {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "k8s.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func expectKind(t *testing.T, e error, k core.Kind) {
	t.Helper()
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != k {
		t.Fatalf("want %v got %v", k, e)
	}
}
func TestPolicyCredentialMatrixAndGuardOrdering(t *testing.T) {
	s := policyStore(t)
	root := identity.User{ID: "root", IsRoot: true}
	sid := "managed"
	a := auth.Context{RealUser: root, EffectiveUser: root, ManagedSessionID: &sid}
	calls := 0
	p := NewPolicy(s, func(r *http.Request, a auth.Context, pattern string) error { calls++; return nil })
	if NewPolicy(s, nil) != nil || NewPolicy(nil, func(*http.Request, auth.Context, string) error { return nil }) != nil {
		t.Fatal("missing mandatory policy dependency admitted")
	}
	for _, tc := range []struct {
		method, pattern string
		deny, withheld  bool
	}{
		{"POST", "/api/v1/k8s/install", true, true}, {"POST", "/api/v1/k8s/clusters", true, true}, {"PATCH", "/api/v1/k8s/clusters/{id}", true, true}, {"DELETE", "/api/v1/k8s/clusters/{id}", true, true}, {"POST", "/api/v1/k8s/clusters/import", true, true},
		{"POST", "/api/v1/k8s/clusters/{id}/actions", false, false}, {"POST", "/api/v1/k8s/clusters/{id}/exec", false, false}, {"POST", "/api/v1/k8s/clusters/{id}/pod-http", false, false},
		{"POST", "/api/v1/k8s/clusters/{id}/k9s", false, true}, {"POST", "/api/v1/k8s/clusters/{id}/test", false, true}, {"PUT", "/api/v1/k8s/clusters/{id}/monitor", false, true}, {"GET", "/api/v1/k8s/discover", false, false},
	} {
		t.Run(tc.method+tc.pattern, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "/api/v1/k8s/clusters/x/actions", nil)
			before := calls
			e := p.Authorize(r, a, tc.pattern)
			if tc.deny {
				expectKind(t, e, core.Forbidden)
				if calls != before {
					t.Fatal("host guard ran before credential gate")
				}
			} else if e != nil {
				t.Fatal(e)
			}
			cred := auth.RequestCredentialFrom(r.Context())
			if !cred.Agent || cred.RootWithheld != tc.withheld {
				t.Fatal(cred)
			}
		})
	}
	denied := core.Error{Kind: core.Forbidden, Detail: "readonly"}
	p = NewPolicy(s, func(*http.Request, auth.Context, string) error { return denied })
	r := httptest.NewRequest("POST", "/api/v1/k8s/clusters/x/exec", nil)
	if e := p.Authorize(r, a, "/api/v1/k8s/clusters/{id}/exec"); e != denied {
		t.Fatal(e)
	}
}
func TestPolicyFeatureTiersAndEnforcedResourceRelaxation(t *testing.T) {
	ctx := context.Background()
	s := policyStore(t)
	u, e := identity.New(s).Create(ctx, "k8s-view", "hash", "View", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(s).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	a := auth.Context{RealUser: u, EffectiveUser: u}
	p := NewPolicy(s, func(*http.Request, auth.Context, string) error { return nil })
	for _, tc := range []struct {
		method, pattern string
		allowed         bool
	}{{"GET", "/api/v1/k8s/status", true}, {"GET", "/api/v1/k8s/discover", false}, {"POST", "/api/v1/k8s/clusters/{id}/test", true}, {"POST", "/api/v1/k8s/clusters/{id}/exec", false}, {"POST", "/api/v1/k8s/clusters/{id}/actions", false}, {"GET", "/api/v1/k8s/monitor/fleet/table", true}, {"PUT", "/api/v1/k8s/clusters/{id}/monitor", false}, {"POST", "/api/v1/k8s/clusters/import", false}} {
		r := httptest.NewRequest(tc.method, "/api/v1/k8s/clusters/missing/exec", nil)
		e = p.Authorize(r, a, tc.pattern)
		if tc.allowed && e != nil {
			t.Fatal(tc, e)
		}
		if !tc.allowed {
			expectKind(t, e, core.Forbidden)
		}
	}
	repo := access.NewResourceAccessRepo(s)
	policy := access.LegacyPolicy(access.K8sCluster, "enforced")
	policy.Mode = access.Enforced
	if _, e = repo.PutPolicy(ctx, policy, 0, access.AccessActor{RealUserID: u.ID}); e != nil {
		t.Fatal(e)
	}
	for _, pattern := range []string{"/api/v1/k8s/clusters/{id}", "/api/v1/k8s/clusters/{id}/exec", "/api/v1/k8s/clusters/{id}/monitor"} {
		r := httptest.NewRequest("PATCH", "/api/v1/k8s/clusters/enforced/exec", nil)
		if e = p.Authorize(r, a, pattern); e != nil {
			t.Fatal(pattern, e)
		}
	}
	// Collection/import cannot be mistaken for a bound resource and lowered.
	r := httptest.NewRequest("POST", "/api/v1/k8s/clusters/enforced", nil)
	expectKind(t, p.Authorize(r, a, "/api/v1/k8s/clusters/import"), core.Forbidden)
}

func TestSourceFeatureBindingUsesRawURIPathNotDecodedPath(t *testing.T) {
	ctx := context.Background()
	s := policyStore(t)
	u, e := identity.New(s).Create(ctx, "encoded-view", "hash", "View", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(s).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	p := access.LegacyPolicy(access.K8sCluster, "encoded")
	p.Mode = access.Enforced
	if _, e = access.NewResourceAccessRepo(s).PutPolicy(ctx, p, 0, access.AccessActor{RealUserID: u.ID}); e != nil {
		t.Fatal(e)
	}
	policy := NewPolicy(s, func(*http.Request, auth.Context, string) error { return nil })
	r := httptest.NewRequest("POST", "/api/v1/k8s/clusters/encoded%2Fname/exec", nil)
	expectKind(t, policy.Authorize(r, auth.Context{RealUser: u, EffectiveUser: u}, "/api/v1/k8s/clusters/{id}/exec"), core.Forbidden)
}
