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

func TestProductHostMediaUsesCapturedDataAndSelectedRepoBeforeShutdown(t *testing.T) {
	f, o := privateProductHost(t)
	o.DataDir = t.TempDir()
	r, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	h := dispatchProduct(http.NotFoundHandler(), r)
	w := usageHostRequest(h, "POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/product/drafts", `{"title":"Actual media owner"}`, f.token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var detail product.ProductStoryDetail
	if e = json.Unmarshal(w.Body.Bytes(), &detail); e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/product/stories/" + detail.Story.ID + "/attachments"
	w = usageHostRequest(h, "POST", path, `{"filename":"owned.txt","mime":"text/plain","data_b64":"b3duZWQ="}`, f.token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var att productrepo.ProductAttachment
	if e = json.Unmarshal(w.Body.Bytes(), &att); e != nil {
		t.Fatal(e)
	}
	real, e := o.Repository.GetAttachment(context.Background(), att.ID)
	if e != nil || real == nil || real.StoryID != detail.Story.ID {
		t.Fatal(real, e)
	}
	if b, e := os.ReadFile(filepath.Join(o.DataDir, att.StoragePath)); e != nil || string(b) != "owned" {
		t.Fatal(string(b), e)
	}
	w = usageHostRequest(h, "GET", "/api/v1/product/attachments/"+att.ID, "", f.token)
	if w.Code != 200 || w.Body.String() != "owned" {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if w = usageHostRequest(h, "GET", "/api/v1/product/attachments/"+att.ID, "", f.token); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e = o.Repository.GetAttachment(context.Background(), att.ID); e != nil {
		t.Fatal("closed borrowed repository", e)
	}
}
