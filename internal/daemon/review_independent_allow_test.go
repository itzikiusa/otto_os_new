package daemon

import (
	"net/http/httptest"
	"testing"
)

func TestIndependentReviewHostSourceAllowMethodOrder(t *testing.T) {
	f := newReviewHostFixture(t)
	// Source routes.rs uses get(...).put(...) (and .delete for bindings).
	// Pinned axum0.8.9 set_endpoint appends GET,HEAD together, before PUT.
	for _, tc := range []struct{ path, want string }{
		{"/api/v1/settings/pr-review", "GET,HEAD,PUT"},
		{"/api/v1/settings/pr-review/presets", "GET,HEAD,PUT"},
		{"/api/v1/repos/private/review-config", "GET,HEAD,PUT,DELETE"},
	} {
		req := httptest.NewRequest("POST", tc.path, nil)
		w := httptest.NewRecorder()
		f.owner.ServeHTTP(w, req)
		if w.Code != 405 {
			t.Fatal(w.Code, w.Body.String())
		}
		if got := w.Header().Get("Allow"); got != tc.want {
			t.Errorf("%s source Allow=%q got=%q", tc.path, tc.want, got)
		}
	}
}
