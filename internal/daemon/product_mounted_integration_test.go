package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
)

func productMountedFixture(t *testing.T) (*bootFixture, string, string) {
	t.Helper()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	root, token := seedAccount(t, f, "product-mounted-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Actual mounted Product", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	return f, token, ws.ID
}

func TestIntegratedProductDeleteUsesActualProfileAttachmentRoots(t *testing.T) {
	f, token, ws := productMountedFixture(t)
	draft := productMountedDraft(t, f, token, ws)
	ctx := context.Background()
	dir, err := ownedStateDirectory(ctx, f.store)
	if err != nil {
		t.Fatal(err)
	}
	repo := productrepo.New(f.store)
	attachment, err := repo.CreateAttachment(ctx, productrepo.NewAttachment{StoryID: draft.Story.ID, WorkspaceID: ws, Filename: "owned.png", Mime: "image/png", SizeBytes: 7, StoragePath: "product/attachments/" + draft.Story.ID + "/owned.png", Kind: "image", Source: "user", CreatedBy: draft.Story.CreatedBy})
	if err != nil {
		t.Fatal(err)
	}
	storyFiles := filepath.Join(dir, "product", "attachments", draft.Story.ID)
	scratch := filepath.Join(dir, "product", "mockup_assist", attachment.ID)
	outside := filepath.Join(dir, "private-unrelated-product-sentinel")
	for _, folder := range []string{storyFiles, scratch} {
		if err = os.MkdirAll(folder, 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(folder, "owned-fixture"), []byte("private"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(outside, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/product/stories/" + draft.Story.ID
	status(t, call(t, f.app.handler, "DELETE", path, "", "", nil), 401)
	if _, err = os.Stat(storyFiles); err != nil {
		t.Fatal("unauthorized request changed files", err)
	}
	status(t, call(t, f.app.handler, "DELETE", path, "", token, nil), http.StatusNoContent)
	status(t, call(t, f.app.handler, "GET", path, "", token, nil), 404)
	for _, folder := range []string{storyFiles, scratch} {
		if _, err = os.Stat(folder); !os.IsNotExist(err) {
			t.Fatal("actual profile files retained", folder, err)
		}
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "keep" {
		t.Fatal("unrelated fixture changed", string(data), err)
	}
	if stored, err := repo.GetAttachment(ctx, attachment.ID); err != nil || stored != nil {
		t.Fatal(stored, err)
	}
}
func productMountedDraft(t *testing.T, f *bootFixture, token, ws string) product.ProductStoryDetail {
	t.Helper()
	w := call(t, f.app.handler, http.MethodPost, "/api/v1/workspaces/"+ws+"/product/drafts", `{"title":"Actual mounted private draft"}`, token, nil)
	status(t, w, http.StatusOK)
	var d product.ProductStoryDetail
	if e := json.Unmarshal(w.Body.Bytes(), &d); e != nil {
		t.Fatal(e)
	}
	if d.Story.ID == "" || d.Story.Title != "Actual mounted private draft" || d.Story.WorkspaceID != ws {
		t.Fatal(d)
	}
	return d
}
func TestIntegratedProductMountedDraftRoundTrip(t *testing.T) {
	f, token, ws := productMountedFixture(t)
	path := "/api/v1/workspaces/" + ws + "/product/drafts"
	status(t, call(t, f.app.handler, http.MethodPost, path, `{"title":"Unauthenticated"}`, "", nil), http.StatusUnauthorized)
	d := productMountedDraft(t, f, token, ws)
	repo := productrepo.New(f.store)
	row, e := repo.GetStory(context.Background(), d.Story.ID)
	if e != nil || row.Title != d.Story.Title {
		t.Fatal(row, e)
	}
	w := call(t, f.app.handler, http.MethodPatch, "/api/v1/product/stories/"+row.ID+"/draft", `{"title":"Edited mounted title","body_md":"Exact private mounted body"}`, token, nil)
	status(t, w, http.StatusOK)
	w = call(t, f.app.handler, http.MethodGet, "/api/v1/product/stories/"+row.ID, "", token, nil)
	status(t, w, http.StatusOK)
	var got product.ProductStoryDetail
	if e = json.Unmarshal(w.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if got.Story.Title != "Edited mounted title" || got.Source == nil || got.Source.BodyMD != "Exact private mounted body" {
		t.Fatal(got)
	}
	f.app.Close()
	status(t, call(t, f.app.handler, http.MethodGet, "/api/v1/product/stories/"+row.ID, "", token, nil), http.StatusServiceUnavailable)
	if _, e = repo.GetStory(context.Background(), row.ID); e != nil {
		t.Fatal("application closed borrowed fixture Store", e)
	}
}
