package daemon

import (
	"net/http"
	"testing"

	"otto/internal/state"
)

func TestMountedLocalDebugAdmissionWithoutAdapter(t *testing.T) {
	packages := t.TempDir()
	tools := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Environment = append(o.Environment,
			"OTTO_FIRST_PARTY_PLUGIN_DIR="+packages,
			"PATH="+tools,
		)
	})
	_, owner := seedAccount(t, f, "debug-route-owner", true)
	_, viewer := seedAccount(t, f, "debug-route-viewer", false)
	const route = "/api/v1/ide/debug/sessions"
	status(t, call(t, f.app.handler, http.MethodGet, route, "", "", nil), http.StatusUnauthorized)
	status(t, call(t, f.app.handler, http.MethodGet, route, "", viewer, nil), http.StatusForbidden)
	list := call(t, f.app.handler, http.MethodGet, route, "", owner, nil)
	status(t, list, http.StatusOK)
	body := jsonBody(t, list)
	if sessions, ok := body["sessions"].([]any); !ok || len(sessions) != 0 {
		t.Fatalf("empty debugger session inventory: %v", body)
	}
	const remote = `{"target":{"kind":"ssh","root":"/never-read"},"language":"go"}`
	status(t, call(t, f.app.handler, http.MethodPost, route, remote, owner, nil), http.StatusBadRequest)
	const local = `{"target":{"kind":"local","root":"/never-read"},"language":"go","launch":{"program":"never-read.go"}}`
	status(t, call(t, f.app.handler, http.MethodPost, route, local, owner, nil), http.StatusBadGateway)
}
