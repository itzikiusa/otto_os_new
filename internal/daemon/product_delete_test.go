package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"otto/internal/product"
	"otto/internal/productrepo"
	"path/filepath"
	"testing"
)

func TestProductHostDeletesWithActualSelectedRuntimeAndOwnedFileRoots(t *testing.T) {
	f, o := privateProductHost(t)
	o.DataDir = t.TempDir()
	r, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	h := dispatchProduct(http.NotFoundHandler(), r)
	w := usageHostRequest(h, "POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/product/drafts", `{"title":"Delete actual owner"}`, f.token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var detail product.ProductStoryDetail
	if e = json.Unmarshal(w.Body.Bytes(), &detail); e != nil {
		t.Fatal(e)
	}
	att, e := o.Repository.CreateAttachment(context.Background(), productrepo.NewAttachment{StoryID: detail.Story.ID, WorkspaceID: f.session.WorkspaceID, Filename: "file", Mime: "text/plain", Kind: "mockup", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	dirs := []string{filepath.Join(o.DataDir, "product", "attachments", detail.Story.ID), filepath.Join(o.DataDir, "product", "mockup_assist", att.ID)}
	for _, dir := range dirs {
		if e = os.MkdirAll(dir, 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, "private"), []byte("owned"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	flag := r.agents.AgentCancels().Register(product.StoryRunCancelKey(detail.Story.ID))
	defer flag.Close()
	w = usageHostRequest(h, "DELETE", "/api/v1/product/stories/"+detail.Story.ID, "malformed ignored body", f.token)
	if w.Code != 204 || !flag.IsCancelled() {
		t.Fatal(w.Code, w.Body.String(), flag.IsCancelled())
	}
	for _, dir := range dirs {
		if _, e = os.Stat(dir); !os.IsNotExist(e) {
			t.Fatal("owned file directory survived", dir, e)
		}
	}
	if _, e = o.Repository.GetStory(context.Background(), detail.Story.ID); e == nil {
		t.Fatal("story survived")
	}
	if e = r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Reader.Exec(`SELECT 1`); e != nil {
		t.Fatal("closed borrowed store", e)
	}
}
