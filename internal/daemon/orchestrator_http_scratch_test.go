package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"testing"
)

// Pinned lib.rs: protected is wrapped auth -> scratch_guard -> feature_guard.
func TestIndependentDirectOrchestratorScratchPrecedesFeatureGuards(t *testing.T) {
	f, owner, fake := directFixture(t)
	actor, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	h := dispatchOrchestrator(httpNotFoundReview{}, owner)
	for _, tail := range []string{"orchestrate", "orchestrate/execute"} {
		for _, method := range []string{"POST", "HEAD", "PUT"} {
			for _, kind := range []string{"human", "mcp", "share", "otp"} {
				a := actor
				switch kind {
				case "mcp":
					a.MCPOnly = true
				case "share":
					a.Scope = &auth.SessionScope{SessionID: "private"}
				case "otp":
					a.Scope = &auth.SessionScope{SessionID: "private", OTPPending: true}
				}
				r := f.request(method, "/api/v1/workspaces/scratch/"+tail, "{")
				r = r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, a))
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != 404 {
					t.Errorf("%s %s %s: expected source scratch404, got%d %s", method, tail, kind, w.Code, w.Body.String())
				}
			}
		}
	}
	if fake.calls != 0 {
		t.Fatal("scratch reached planner")
	}
}

type httpNotFoundReview struct{}

func (httpNotFoundReview) ServeHTTP(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) }
