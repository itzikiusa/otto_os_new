package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/productrepo"
)

// Real in-process application composition; no provider or engine process is
// launched. Kept off graph for coordinator-owned execution/publication.
func TestIntegratedProductMediaUsesActualSelectedStoreAndProfile(t *testing.T) {
	f, token, ws := productMountedFixture(t)
	draft := productMountedDraft(t, f, token, ws)
	path := "/api/v1/product/stories/" + draft.Story.ID + "/attachments"
	body := `{"filename":"mounted.html","mime":"text/html","data_b64":"PHA+bW91bnRlZDwvcD4="}`
	status(t, call(t, f.app.handler, http.MethodPost, path, body, "", nil), 401)
	w := call(t, f.app.handler, http.MethodPost, path, body, token, nil)
	status(t, w, 200)
	var att productrepo.ProductAttachment
	if e := json.Unmarshal(w.Body.Bytes(), &att); e != nil {
		t.Fatal(e)
	}
	repo := productrepo.New(f.store)
	stored, e := repo.GetAttachment(context.Background(), att.ID)
	if e != nil || stored == nil || stored.StoryID != draft.Story.ID || stored.WorkspaceID != ws {
		t.Fatal(stored, e)
	}
	dir, e := ownedStateDirectory(context.Background(), f.store)
	if e != nil {
		t.Fatal(e)
	}
	old := filepath.Join(dir, att.StoragePath)
	if b, e := os.ReadFile(old); e != nil || string(b) != "<p>mounted</p>" {
		t.Fatal(string(b), e)
	}
	item := "/api/v1/product/attachments/" + att.ID
	w = call(t, f.app.handler, http.MethodGet, item, "", token, nil)
	status(t, w, 200)
	if w.Body.String() != "<p>mounted</p>" || w.Header().Get("Content-Security-Policy") == "" {
		t.Fatal(w.Header(), w.Body.String())
	}
	w = call(t, f.app.handler, http.MethodPut, item+"/content", `{"data_b64":"PHA+ZWRpdGVkPC9wPg==","base_updated_at":"`+att.UpdatedAt.RFC3339()+`"}`, token, nil)
	status(t, w, 200)
	var updated productrepo.ProductAttachment
	if e = json.Unmarshal(w.Body.Bytes(), &updated); e != nil {
		t.Fatal(e)
	}
	if updated.StoragePath == att.StoragePath {
		t.Fatal("immutable revision not published")
	}
	w = call(t, f.app.handler, http.MethodPost, item+"/annotations", `{"x_pct":1,"y_pct":2,"body":"real mounted pin"}`, token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"x_pct":1.0,"y_pct":2.0`) {
		t.Fatal("source float kind lost", w.Body.String())
	}
	status(t, call(t, f.app.handler, http.MethodDelete, item, "", token, nil), 204)
	if _, e = os.Stat(filepath.Join(dir, updated.StoragePath)); !os.IsNotExist(e) {
		t.Fatal("published file retained", e)
	}
	if _, e = os.Stat(old); e != nil {
		t.Fatal("old source revision removed too early", e)
	}
}
