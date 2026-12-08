package daemon

import (
	"context"
	"encoding/json"
	"testing"

	"otto/internal/canvas"
	"otto/internal/workspaces"
)

func TestIntegratedCanvasMountedSourceCRUD(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	status(t, call(t, f.app.handler, "GET", "/api/v1/canvas/scenes", "", "", nil), 401)
	root, token := seedAccount(t, f, "mounted-canvas-root", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Mounted private canvas", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/canvas/scenes"
	w := call(t, f.app.handler, "POST", base, `{"title":"Mounted scene","doc":{"type":"excalidraw","elements":[]}}`, token, nil)
	status(t, w, 201)
	var scene canvas.Scene
	if err := json.Unmarshal(w.Body.Bytes(), &scene); err != nil || scene.ID == "" {
		t.Fatal(scene, err)
	}
	stored, err := canvas.NewRepo(f.store).Get(context.Background(), scene.ID)
	if err != nil || stored == nil || stored.CreatedBy != root.ID || stored.Title != "Mounted scene" {
		t.Fatal(stored, err)
	}
	item := "/api/v1/canvas/scenes/" + scene.ID
	status(t, call(t, f.app.handler, "GET", item, "", token, nil), 200)
	// Missing source-required prompt must reach the actual assist extractor.
	// This request never launches a provider.
	status(t, call(t, f.app.handler, "POST", item+"/assist", `{}`, token, nil), 422)
	status(t, call(t, f.app.handler, "POST", "/api/v1/canvas/assist/preview", `{}`, token, nil), 422)
	stopped := call(t, f.app.handler, "POST", item+"/assist/stop", "", token, nil)
	status(t, stopped, 200)
	if stopped.Body.String() != `{"stopping":false}` {
		t.Fatal(stopped.Body.String())
	}
	status(t, call(t, f.app.handler, "DELETE", item, "", token, nil), 204)
	status(t, call(t, f.app.handler, "GET", item, "", token, nil), 404)
}
