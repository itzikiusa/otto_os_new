package workgraphhttp

import (
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/core"
	"strings"
	"testing"
)

// Source feature_guard orders credential/managed-read-only, Scope, then grants.
func TestSourceCredentialGuardBeforeScopeBeforeMissionGrant(t *testing.T) {
	f := fixture(t)
	id := "private-managed"
	for _, denyGuard := range []bool{true, false} {
		calls := 0
		policy := NewPolicy(f.store, func(*http.Request, auth.Context, string) error {
			calls++
			if denyGuard {
				return core.Error{Kind: core.Forbidden, Detail: "private managed read-only guard"}
			}
			return nil
		})
		h, e := New(Options{Service: f.svc, Policy: policy, Resolve: func(*http.Request) (auth.Context, error) {
			return auth.Context{EffectiveUser: f.denied, ManagedSessionID: &id, Scope: &auth.SessionScope{}}, nil
		}})
		if e != nil {
			t.Fatal(e)
		}
		r := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.ws+"/workgraph/backfill", strings.NewReader("invalid"))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		want := "share token is scoped"
		if denyGuard {
			want = "private managed read-only guard"
		}
		if calls != 1 || w.Code != 403 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("guard=%v calls=%d status=%d body=%s", denyGuard, calls, w.Code, w.Body.String())
		}
	}
}
