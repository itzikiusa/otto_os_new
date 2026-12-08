package daemon

import (
	"strconv"
	"testing"
)

func TestReviewMountedHeadAuthenticationPreservesRepresentationLength(t *testing.T) {
	f := integrated(t, nil)
	g := call(t, f.app.handler, "GET", "/api/v1/workspaces/private/connection-sections", "", "", nil)
	status(t, g, 401)
	h := call(t, f.app.handler, "HEAD", "/api/v1/workspaces/private/connection-sections", "", "", nil)
	status(t, h, 401)
	if h.Body.Len() != 0 {
		t.Fatal("HEAD body retained")
	}
	if got, want := h.Header().Get("Content-Length"), strconv.Itoa(g.Body.Len()); got != want {
		t.Fatalf("HEAD representation length=%q want %q", got, want)
	}
}
