package daemon

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/spa"
	"otto/internal/state"
)

func TestOwnedDaemonExternalUIAssetsAndReservedBackendMisses(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("<main>rewrite onboarding UI</main>"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "assets", "main-AbCdEfGh.js"), []byte("export {}"), 0600); err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(_ *state.Store, options *BootOptions) { options.UIAssetDir = root })
	for _, path := range []string{"/", "/onboarding", "/git/repo?x=1"} {
		w := call(t, f.app.handler, "GET", path, "", "", nil)
		status(t, w, 200)
		if w.Body.String() != "<main>rewrite onboarding UI</main>" || w.Header().Get("Content-Security-Policy") != spa.CSP {
			t.Fatal(path, w.Header(), w.Body.String())
		}
	}
	w := call(t, f.app.handler, "GET", "/assets/main-AbCdEfGh.js", "", "", nil)
	status(t, w, 200)
	if w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatal(w.Header())
	}
	for _, path := range []string{"/api/v1/workflows", "/ws/term/unavailable", "/assets/missing.js"} {
		w := call(t, f.app.handler, "GET", path, "", "", nil)
		want := 404
		if path == "/ws/term/unavailable" {
			// The terminal is now mounted and authenticates before upgrading.
			want = 401
		}
		status(t, w, want)
		if w.Body.String() == "<main>rewrite onboarding UI</main>" {
			t.Fatal("backend/build miss hidden by SPA", path)
		}
	}
	w = call(t, f.app.handler, "GET", "/api/v1/meta", "", "", nil)
	status(t, w, http.StatusOK)
	if jsonBody(t, w)["needs_onboarding"] != true {
		t.Fatal("UI fallback shadowed metadata")
	}
}
