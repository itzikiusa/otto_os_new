package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/state"
)

func TestIntegratedLibraryCRUDUsesSharedOwnedRootsAndActualPolicy(t *testing.T) {
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
	_, root := seedAccount(t, f, "library-root", true)
	_, outside := seedAccount(t, f, "library-other", false)
	path := "/api/v1/library/souls/guide"
	status(t, call(t, f.app.handler, "PUT", path, `{"body":"synthetic shared soul"}`, outside, nil), 403)
	response := call(t, f.app.handler, "PUT", path, `{"body":"synthetic shared soul"}`, root, nil)
	status(t, response, 200)
	dir, e := ownedStateDirectory(context.Background(), f.store)
	if e != nil {
		t.Fatal(e)
	}
	bytes, e := os.ReadFile(filepath.Join(dir, "library", "souls", "guide.md"))
	if e != nil || string(bytes) != "synthetic shared soul" {
		t.Fatal(string(bytes), e)
	}
	response = call(t, f.app.handler, "GET", path, "", root, nil)
	status(t, response, 200)
	if !strings.Contains(response.Body.String(), "synthetic shared soul") {
		t.Fatal(response.Body.String())
	}
	status(t, call(t, f.app.handler, "PUT", "/api/v1/library/default-soul", `{"name":"guide"}`, root, nil), 200)
	for _, path := range []string{"/api/v1/library/souls", "/api/v1/library/context", "/api/v1/library/skills", "/api/v1/library/provider-skills"} {
		status(t, call(t, f.app.handler, "GET", path, "", root, nil), 200)
	}
	response = call(t, f.app.handler, "PATCH", path, "", "", nil)
	status(t, response, 405)
	if response.Header().Get("Allow") != "GET,HEAD,PUT,DELETE" {
		t.Fatal(response.Header())
	}
	status(t, call(t, f.app.handler, "DELETE", path, "", root, nil), 204)
	if _, e = os.Stat(filepath.Join(dir, "library", "souls", "guide.md")); !os.IsNotExist(e) {
		t.Fatal("actual library entry not deleted", e)
	}
	response = call(t, f.app.handler, "GET", "/api/v1/library/skills/import", "", "", nil)
	status(t, response, 405)
	if response.Header().Get("Allow") != "POST" || response.Body.Len() != 0 {
		t.Fatal("static import method matched generic skill auth first", response.Header(), response.Body.String())
	}
	response = call(t, f.app.handler, "HEAD", "/api/v1/library/skills/absent/file", "", root, nil)
	status(t, response, 400)
	if response.Body.Len() != 0 || response.Header().Get("Content-Length") == "" {
		t.Fatal("HEAD extractor rejection retained body", response.Header(), response.Body.String())
	}
}
