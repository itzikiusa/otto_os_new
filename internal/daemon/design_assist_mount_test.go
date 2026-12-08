package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/designassist"
	"otto/internal/designhall"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

// Only private SQLite/files/HTTP. Closing the actual shared Turn service before
// an assist request proves the mount borrows it and cannot invent agent output.
func TestIntegratedDesignAssistActualSharedRuntimeAndSourceRoutes(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	root, token := seedAccount(t, f, "design-assist-mounted-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Assist workspace", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/design/learned?workspace_id="+ws.ID, "", "", nil), 401)
	payload, _ := json.Marshal(map[string]string{"workspace_id": ws.ID, "format": "html", "title": "Mounted assist", "content": "<p>base</p>"})
	response := call(t, f.app.handler, "POST", "/api/v1/design/artifacts", string(payload), token, nil)
	status(t, response, 201)
	var saved designhall.SaveResult
	if e = json.Unmarshal(response.Body.Bytes(), &saved); e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/design/artifacts/" + saved.Artifact.ID
	status(t, call(t, f.app.handler, "GET", path+"/assist", "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", path+"/variants", "", token, nil), 200)
	status(t, call(t, f.app.handler, "HEAD", path+"/assist", "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", "/api/v1/design/learned?workspace_id="+ws.ID, "", token, nil), 200)
	body, _ := json.Marshal(map[string]string{"workspace_id": ws.ID})
	status(t, call(t, f.app.handler, "POST", "/api/v1/design/learned/extract", string(body), token, nil), 200)
	if e = f.app.database.assistant.turns.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	response = call(t, f.app.handler, "POST", path+"/assist", `{"prompt":"Refine the private document","provider":"claude"}`, token, nil)
	status(t, response, 202)
	var turn designassist.Turn
	if e = json.Unmarshal(response.Body.Bytes(), &turn); e != nil || turn.Status != "failed" || turn.Error == nil || !strings.Contains(*turn.Error, "closed") || turn.SessionID != nil || turn.VersionID != nil {
		t.Fatal(turn, e)
	}
	fresh, e := f.app.designHall.service.Store().RequireArtifact(context.Background(), saved.Artifact.ID)
	if e != nil || *fresh.HeadVersionID != saved.Version.ID {
		t.Fatal(fresh, e)
	}
}
