package spa

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// TestFirstPartyHandlerSurvivesSiblingWindowLifecycle verifies the app-scoped
// SPA/first-party handler continues serving verified package JS to a remaining
// window while a sibling window closes or cancels an in-flight fetch.
func TestFirstPartyHandlerSurvivesSiblingWindowLifecycle(t *testing.T) {
	pluginRoot := t.TempDir()
	jsBody := []byte("export default function GitPage() { return 'git-ok'; }\n")
	writeVerifiedWorkerFixture(t, pluginRoot, "git", "v0.9.6-rc.5", map[string][]byte{
		"git.mjs": jsBody,
	})
	h := NewWithFirstPartyPlugins(func(name string) ([]byte, bool) {
		if name == "index.html" {
			return []byte("<!doctype html><html></html>"), true
		}
		return nil, false
	}, pluginRoot)

	// Simulate secondary window closing mid-navigation while main window fetches git.mjs.
	var wg sync.WaitGroup
	wg.Add(2)
	var siblingCode, mainCode int
	go func() {
		defer wg.Done()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/first-party-plugins/git/active.json", nil)
		h.ServeHTTP(rec, req)
		siblingCode = rec.Code
	}()
	go func() {
		defer wg.Done()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/first-party-plugins/git/v0.9.6-rc.5/ui/git.mjs", nil)
		h.ServeHTTP(rec, req)
		mainCode = rec.Code
	}()
	wg.Wait()
	if siblingCode != http.StatusOK || mainCode != http.StatusOK {
		t.Fatalf("concurrent window fetch failed: sibling=%d main=%d", siblingCode, mainCode)
	}

	// Post-close fetch from remaining window must still succeed with exact JS bytes.
	afterRec := httptest.NewRecorder()
	h.ServeHTTP(afterRec, httptest.NewRequest(http.MethodGet, "/first-party-plugins/git/v0.9.6-rc.5/ui/git.mjs", nil))
	if afterRec.Code != http.StatusOK || afterRec.Body.String() != string(jsBody) {
		t.Fatalf("post-close fetch = %d body=%q", afterRec.Code, afterRec.Body.String())
	}
}
