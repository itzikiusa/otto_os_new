package daemon

import (
	"context"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

func TestProviderUpdateMountedSourceErrorsWithoutExecutingTool(t *testing.T) {
	f := integrated(t, nil)
	owner, token := seedAccount(t, f, "provider-update-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Provider update", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws.ID + "/providers/update"
	status(t, call(t, f.app.handler, "POST", path, `{"provider":"not-configured"}`, "", nil), 401)
	w := call(t, f.app.handler, "POST", path, `{"provider":"not-configured"}`, token, nil)
	status(t, w, 400)
	if !strings.Contains(w.Body.String(), "provider 'not-configured' has no update command") {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.app.handler, "GET", path, "", token, nil), 405)
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/scratch/providers/update", `{"provider":"not-configured"}`, token, nil), 404)
	w = call(t, f.app.handler, "POST", "/api/v1/workspaces/%FF/providers/update", `{}`, token, nil)
	status(t, w, 400)
	if w.Body.String() != "Invalid URL: Invalid UTF-8 in `id`" {
		t.Fatal(w.Body.String())
	}
}
