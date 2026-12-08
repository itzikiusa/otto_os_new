package daemon

import (
	"net/http"
	"otto/internal/review"
	"testing"
)

// Coordinator activates this file after application composition. Until then it
// deliberately remains off graph: a successful helper is not a mounted API.
func TestIntegratedReviewActualMountedSource28(t *testing.T) {
	f := integrated(t, nil)
	for _, binding := range review.HTTPBindings() {
		t.Run(binding.Method+binding.Pattern, func(t *testing.T) {
			status(t, call(t, f.app.handler, binding.Method, binding.Pattern, "", "", nil), http.StatusUnauthorized)
		})
	}
	_, token := seedAccount(t, f, "review-mount-root", true)
	status(t, call(t, f.app.handler, "GET", "/api/v1/settings/pr-review", "", token, nil), 200)
	w := call(t, f.app.handler, "HEAD", "/api/v1/settings/pr-review", "", token, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 {
		t.Fatal("mountedHEAD leaked body", w.Body.String())
	}
}
