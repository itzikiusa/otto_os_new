package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/canvas"
	"otto/internal/product"
	"testing"
)

func TestProductLinkedCanvasesUsesSharedCanvasHTTPAndRealStoryLinks(t *testing.T) {
	f, o := privateProductHost(t)
	ctx := context.Background()
	c, err := composeCanvas(ctx, f.store, f.tokens, f.policy, o.Manager, f.bus)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	o.Canvas = c.repo
	p, err := composeProduct(ctx, f.store, f.tokens, f.policy, f.bus, o)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx)
	if p.leaf.CanvasRepository() != c.repo {
		t.Fatal("replaced selected Canvas repository")
	}
	h := dispatchProduct(dispatchCanvas(http.NotFoundHandler(), c), p)
	draft := usageHostRequest(h, "POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/product/drafts", `{"title":"Linked Story"}`, f.token)
	if draft.Code != 200 {
		t.Fatal(draft.Code, draft.Body.String())
	}
	var detail product.ProductStoryDetail
	if err = json.Unmarshal(draft.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	created := usageHostRequest(h, "POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/canvas/scenes", `{"title":"Unlinked","doc":{"schema":1,"nodes":[],"edges":[],"slides":[]}}`, f.token)
	if created.Code != 201 {
		t.Fatal(created.Code, created.Body.String())
	}
	var scene canvas.Scene
	if err = json.Unmarshal(created.Body.Bytes(), &scene); err != nil {
		t.Fatal(err)
	}
	linked := usageHostRequest(h, "PUT", "/api/v1/canvas/scenes/"+scene.ID, `{"story_id":"`+detail.Story.ID+`"}`, f.token)
	if linked.Code != 200 {
		t.Fatal(linked.Code, linked.Body.String())
	}
	path := "/api/v1/product/stories/" + detail.Story.ID + "/linked-canvases"
	got := usageHostRequest(h, "GET", path, "", f.token)
	var rows []canvas.SceneSummary
	if got.Code != 200 {
		t.Fatal(got.Code, got.Body.String())
	}
	if err = json.Unmarshal(got.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].ID != scene.ID {
		t.Fatal(rows, err)
	}
	// Source canvas.spec also creates an initially story-linked scene rather
	// than attaching an existing one. Exercise both original HTTP directions.
	createdLinked := usageHostRequest(h, "POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/canvas/scenes", `{"title":"Created linked","story_id":"`+detail.Story.ID+`","doc":{"schema":1,"nodes":[],"edges":[],"slides":[]}}`, f.token)
	if createdLinked.Code != 201 {
		t.Fatal(createdLinked.Code, createdLinked.Body.String())
	}
	var direct canvas.Scene
	if err = json.Unmarshal(createdLinked.Body.Bytes(), &direct); err != nil {
		t.Fatal(err)
	}
	got = usageHostRequest(h, "GET", path, "", f.token)
	if err = json.Unmarshal(got.Body.Bytes(), &rows); got.Code != 200 || err != nil || len(rows) != 2 {
		t.Fatal(got.Code, rows, err)
	}
	found := false
	for _, item := range rows {
		if item.ID == direct.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("initial story_id link missing", rows)
	}
	if err = p.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if got = usageHostRequest(h, "GET", path, "", f.token); got.Code != 503 {
		t.Fatal("closed Product admission", got.Code)
	}
	if _, err = c.repo.Get(ctx, scene.ID); err != nil {
		t.Fatal("closed borrowed Canvas", err)
	}
	if f.manager.LiveCount() != 0 {
		t.Fatal("linking started provider")
	}
}
