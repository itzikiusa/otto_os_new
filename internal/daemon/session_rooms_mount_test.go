package daemon

import (
	"context"
	"otto/internal/access"
	"testing"
)

// Exercises the assembled application, not a separately wrapped leaf router.
// No session/PTY/provider is started by this fixture.
func TestIntegratedSessionRoomsSourceMounted(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "mounted-session-rooms-root", true)
	status(t, call(t, f.app.handler, "GET", "/api/v1/rooms", "", "", nil), 401)
	status(t, call(t, f.app.handler, "GET", "/api/v1/rooms", "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", "/api/v1/room-settings", "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", "/api/v1/room-recap-capabilities", "", token, nil), 200)
	status(t, call(t, f.app.handler, "POST", "/api/v1/room-join", "{", "", nil), 400)
	viewer, viewToken := seedAccount(t, f, "mounted-session-rooms-viewer", false)
	if e := f.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/rooms", "", viewToken, nil), 200)
	status(t, call(t, f.app.handler, "HEAD", "/api/v1/rooms", "", viewToken, nil), 403)
}
