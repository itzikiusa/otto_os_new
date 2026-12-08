package daemon

import (
	"context"
	"otto/internal/workspaces"
	"testing"
)

func TestIntegratedWorkspaceRelayAndBroadcastUseActualSessionHTTP(t *testing.T) {
	f := integrated(t, nil)
	u, token := seedAccount(t, f, "relay-owner", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Relay owner fixture", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, action := range []string{"relay", "broadcast"} {
		path := "/api/v1/workspaces/" + ws.ID + "/" + action
		status(t, call(t, f.app.handler, "POST", path, `{"text":"hello"}`, "", nil), 401)
		w := call(t, f.app.handler, "POST", path, `{"text":"hello"}`, token, nil)
		status(t, w, 200)
		r := jsonBody(t, w)
		ids, ok := r["session_ids"].([]any)
		if !ok || len(ids) != 0 {
			t.Fatal(r)
		}
		if action == "relay" && (r["unaddressed"] != true || r["text"] != "hello") {
			t.Fatal(r)
		}
	}
}
