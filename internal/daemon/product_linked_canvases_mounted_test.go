package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/canvas"
	"otto/internal/product"
	"otto/internal/workspaces"
	"testing"
)

func TestIntegratedProductLinkedCanvasesUsesActualCanvas(t *testing.T) {
	f := integrated(t, nil)
	root, token := seedAccount(t, f, "canvas-link-mounted", true)
	if f.app.product.leaf.CanvasRepository() != f.app.canvas.repo {
		t.Fatal("Product does not borrow actual Canvas")
	}
	ws, e := workspaces.New(f.store).Create(context.Background(), "Mounted link", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	d := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/product/drafts", `{"title":"Mounted linked story"}`, token, nil)
	status(t, d, 200)
	var story product.ProductStoryDetail
	if e = json.Unmarshal(d.Body.Bytes(), &story); e != nil {
		t.Fatal(e)
	}
	created := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/canvas/scenes", `{"title":"Mounted canvas","doc":{"schema":1,"nodes":[],"edges":[],"slides":[]}}`, token, nil)
	status(t, created, 201)
	var scene canvas.Scene
	if e = json.Unmarshal(created.Body.Bytes(), &scene); e != nil {
		t.Fatal(e)
	}
	linked := call(t, f.app.handler, "PUT", "/api/v1/canvas/scenes/"+scene.ID, `{"story_id":"`+story.Story.ID+`"}`, token, nil)
	status(t, linked, 200)
	path := "/api/v1/product/stories/" + story.Story.ID + "/linked-canvases"
	status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
	got := call(t, f.app.handler, "GET", path, "", token, nil)
	status(t, got, 200)
	var rows []canvas.SceneSummary
	if e = json.Unmarshal(got.Body.Bytes(), &rows); e != nil || len(rows) != 1 || rows[0].ID != scene.ID {
		t.Fatal(rows, e)
	}
	status(t, call(t, f.app.handler, "HEAD", path, "", token, nil), 200)
}
