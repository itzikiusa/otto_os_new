package daemon

import "testing"

// Kept separate from direct composition: root must mount the public capability
// routes outside bearer-only middleware while retaining the shared host guard.
func TestIntegratedGameRoomsActualMount(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "private-mounted-game-owner", true)
	status(t, call(t, f.app.handler, "POST", "/api/v1/game-rooms", "{", "", nil), 401)
	status(t, call(t, f.app.handler, "POST", "/api/v1/game-rooms", `{"name":"Host","config":{"game":"shooter","map":"isle"}}`, token, nil), 200)
	status(t, call(t, f.app.handler, "POST", "/api/v1/game-room-join", "{", "", nil), 400)
}
