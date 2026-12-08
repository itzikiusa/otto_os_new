package daemon

import (
	"context"
	"github.com/gin-gonic/gin"
	"otto/internal/access"
	"otto/internal/auth"
	"strings"
	"testing"
)

// Actual repositories/credential/grant gates, but this does not claim the
// production application binding while its runtime-sweep prerequisite is absent.
func TestCapabilityHTTPSourcePolicyAndHEAD(t *testing.T) {
	service, f, token, _ := capServiceFixture(t)
	router := gin.New()
	router.HandleMethodNotAllowed = true
	fallback := mountCapabilities(router, service, auth.New(f.store), authRoutePolicy{store: f.store, grants: access.NewGrantsRepo(f.store)})
	router.NoMethod(fallback)
	handler := suppressHeadBodies(router)
	_, ordinary := seedAccount(t, f, "cap-ordinary", false)
	u, granted := seedAccount(t, f, "cap-granted", false)
	if e := access.NewGrantsRepo(f.store).SetGrants(context.Background(), u.ID, []access.Grant{{Feature: access.Settings, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{"/api/v1/capabilities", "/api/v1/support-bundle"} {
		status(t, call(t, handler, "GET", path, "", "", nil), 401)
		status(t, call(t, handler, "GET", path, "", ordinary, nil), 403)
		r := call(t, handler, "GET", path, "", granted, nil)
		status(t, r, 403)
		if !strings.Contains(r.Body.String(), "requires root") {
			t.Fatal(r.Body.String())
		}
		r = call(t, handler, "GET", path, "", token, nil)
		status(t, r, 200)
		h := call(t, handler, "HEAD", path, "", token, nil)
		status(t, h, 200)
		if h.Body.Len() != 0 || h.Header().Get("Content-Length") != r.Header().Get("Content-Length") {
			t.Fatal("HEAD")
		}
		r = call(t, handler, "PURGE", path, `{`, granted, nil)
		status(t, r, 405)
		if r.Header().Get("Allow") != "GET,HEAD" {
			t.Fatal("Allow")
		}
	}
}
