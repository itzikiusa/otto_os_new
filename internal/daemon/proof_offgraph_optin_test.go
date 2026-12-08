//go:build proof_mount_pending

package daemon

import "testing"

// Coordinator-only actual application evidence before root mounting. This
// intentionally records missing app routes, not a successful stand-in handler.
// Root replaces this pre-mount assertion with mounted behavior at integration.
func TestProofHostActualApplicationCurrentlyOffgraph(t *testing.T) {
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "proof-offgraph-root", true)
	for _, path := range []string{"/api/v1/workspaces/absent/proof-packs", "/api/v1/workspaces/absent/proof-summary", "/api/v1/proof-packs/absent", "/api/v1/reviews/absent/proof-pack", "/api/v1/repos/absent/proof-config"} {
		w := call(t, f.app.handler, "GET", path, "", token, nil)
		if w.Code != 404 {
			t.Fatal("offgraph route unexpectedly mounted", path, w.Code, w.Body.String())
		}
	}
}
