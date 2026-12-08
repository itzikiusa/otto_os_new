package daemon

import (
	"context"
	"otto/internal/memory"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestIntegratedProductMemoryIngestActualOwner(t *testing.T) {
	f, token, ws := productMountedFixture(t)
	path := "/api/v1/workspaces/" + ws + "/product/stories/missing/memory/ingest"
	status(t, call(t, f.app.handler, "POST", path, "", "", nil), 401)
	w := call(t, f.app.handler, "POST", path, "invalid ignored", token, nil)
	status(t, w, 200)
	if w.Body.String() != `{"ingested":0}` {
		t.Fatal(w.Body.String())
	}
	ctx := context.Background()
	if _, e := f.app.product.repo.CreateLearning(ctx, productrepo.NewLearning{WorkspaceID: ws, Kind: "rule", Title: "App bound shared memory", Body: "retained", RefsJSON: "[]", CreatedBy: "owner"}); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 2; i++ {
		w = call(t, f.app.handler, "POST", path, "invalid ignored", token, nil)
		status(t, w, 200)
		if w.Body.String() != `{"ingested":1}` {
			t.Fatal(w.Body.String())
		}
	}
	rows, e := f.app.memory.service.List(ctx, ws, memory.ListFilter{Limit: 100})
	if e != nil || len(rows) != 1 || rows[0].Title != "App bound shared memory" {
		t.Fatal(rows, e)
	}
	status(t, call(t, f.app.handler, "PURGE", path, "", token, nil), 405)
	if !f.app.product.memory.UsesMemory(f.app.memory.service) {
		t.Fatal("memory owner drift")
	}
	w = call(t, f.app.handler, "POST", strings.Replace(path, ws, "scratch", 1), "", token, nil)
	status(t, w, 404)
}
