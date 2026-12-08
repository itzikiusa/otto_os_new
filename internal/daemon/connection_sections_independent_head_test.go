package daemon

import (
	"testing"
)

func TestReviewSectionsMountedHeadAuthenticationHasNoBody(t *testing.T) {
	f := integrated(t, nil)
	w := call(t, f.app.handler, "HEAD", "/api/v1/workspaces/private/connection-sections", "", "", nil)
	status(t, w, 401)
	if w.Body.Len() != 0 {
		t.Fatalf("HEAD authentication retained %d response bytes: %s", w.Body.Len(), w.Body.String())
	}
}
