package daemon

import (
	"context"
	"strings"
	"testing"

	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestIntegratedNameThemesDriveRealSessionAllocation(t *testing.T) {
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
	u, token := seedAccount(t, f, "names-owner", true)
	_, other := seedAccount(t, f, "names-other", true)
	path := "/api/v1/name-themes"
	status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
	w := call(t, f.app.handler, "POST", path, `{"label":"Private names","names":["Remote Continuity"]}`, token, nil)
	status(t, w, 200)
	id := jsonBody(t, w)["id"].(string)
	status(t, call(t, f.app.handler, "PUT", path+"/active", `{"theme_id":"`+id+`"}`, token, nil), 200)
	status(t, call(t, f.app.handler, "DELETE", path+"/"+id, "", other, nil), 404)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Naming fixture", home, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	w = call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/sessions", `{"kind":"agent","provider":"shell"}`, token, nil)
	status(t, w, 200)
	if jsonBody(t, w)["title"] != "Remote Continuity" {
		t.Fatal("actual manager did not use saved active theme", w.Body.String())
	}
	w = call(t, f.app.handler, "GET", path, "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "Private names") {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.app.handler, "DELETE", path+"/"+id, "", token, nil), 204)
	w = call(t, f.app.handler, "GET", path, "", token, nil)
	status(t, w, 200)
	if jsonBody(t, w)["active"] != "none" {
		t.Fatal(w.Body.String())
	}
}
