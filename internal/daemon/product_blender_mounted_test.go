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
	"strings"
	"testing"
)

// This root-only staged fixture never supplies a fake Blender executor. A
// private non-executable regular file wins source discovery, so version probing
// cannot launch an installed Blender or inspect real user configuration.
func blenderMountedFixture(t *testing.T) (*bootFixture, string, product.ProductStoryDetail, productrepo.ProductAttachment, string) {
	t.Helper()
	program := filepath.Join(t.TempDir(), "private-non-executable-blender")
	if err := os.WriteFile(program, []byte("private fixture, not an executable"), 0600); err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.Environment = append(append([]string{}, o.Environment...), "PATH=", "OTTO_BLENDER="+program)
	})
	root, token := seedAccount(t, f, "blender-mounted-root", true)
	workspace, err := workspaces.New(f.store).Create(context.Background(), "Private Blender binding", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	draft := productMountedDraft(t, f, token, workspace.ID)
	dir, err := ownedStateDirectory(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	relative := "product/attachments/" + draft.Story.ID + "/private-scene.json"
	full := filepath.Join(dir, filepath.FromSlash(relative))
	if err = os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	content := []byte(`{"type":"otto-scene3d","version":1,"objects":[]}`)
	if err = os.WriteFile(full, content, 0600); err != nil {
		t.Fatal(err)
	}
	attachment, err := productrepo.New(f.store).CreateAttachment(context.Background(), productrepo.NewAttachment{WorkspaceID: workspace.ID, StoryID: draft.Story.ID, Filename: "private-scene.json", Mime: product.DesignScene3D.MIME(), SizeBytes: int64(len(content)), StoragePath: relative, Kind: "design", Source: "user", CreatedBy: root.ID})
	if err != nil {
		t.Fatal(err)
	}
	return f, token, draft, attachment, program
}

func TestIntegratedProductBlenderActualAppFourRoutesAndNativeMissingStatus(t *testing.T) {
	f, token, draft, attachment, program := blenderMountedFixture(t)
	profile, err := ownedStateDirectory(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(profile, "product", "blender_jobs")); !os.IsNotExist(err) {
		t.Fatal("background-disabled construction started a Blender render", err)
	}
	script := "/api/v1/product/stories/" + draft.Story.ID + "/design/" + attachment.ID + "/blender-script"
	render := "/api/v1/product/stories/" + draft.Story.ID + "/design/" + attachment.ID + "/blender-render"
	for _, route := range []struct{ method, path string }{{"GET", "/api/v1/product/design/blender"}, {"GET", "/api/v1/product/design/jobs/missing"}, {"GET", script}, {"POST", render}} {
		status(t, call(t, f.app.handler, route.method, route.path, "", "", nil), http.StatusUnauthorized)
	}
	w := call(t, f.app.handler, "GET", "/api/v1/product/design/blender", "", token, nil)
	status(t, w, http.StatusOK)
	var got product.BlenderStatus
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Installed || got.Version != nil || got.Path == nil || *got.Path != program {
		t.Fatal("actual native executor incorrectly installed non-executable fixture", got)
	}
	w = call(t, f.app.handler, "GET", script, "", token, nil)
	status(t, w, http.StatusOK)
	if w.Header().Get("Content-Type") != "text/x-python; charset=utf-8" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Disposition") != `attachment; filename="private-scene.blender.py"` || !strings.Contains(w.Body.String(), "scene.glb") {
		t.Fatal("mounted source script response differs", w.Header(), w.Body.String())
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/product/design/jobs/missing", "", token, nil), http.StatusNotFound)
	status(t, call(t, f.app.handler, "POST", "/api/v1/product/stories/missing/design/missing/blender-render", "", token, nil), http.StatusNotFound)
	w = call(t, f.app.handler, "HEAD", script, "", token, nil)
	status(t, w, http.StatusOK)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD returned Python bytes", w.Body.String())
	}
	f.app.Close()
	status(t, call(t, f.app.handler, "GET", script, "", token, nil), http.StatusServiceUnavailable)
	if _, err := productrepo.New(f.store).GetStory(context.Background(), draft.Story.ID); err != nil {
		t.Fatal("application closed borrowed Product Store", err)
	}
}
