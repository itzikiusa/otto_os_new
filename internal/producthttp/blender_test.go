package producthttp

import (
	"context"
	"os"
	"otto/internal/events"
	"otto/internal/product"
	"otto/internal/productrepo"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type blenderHTTPExecutor struct{}

func (blenderHTTPExecutor) Run(ctx context.Context, c product.BlenderCommand) (product.BlenderOutput, error) {
	if c.Version {
		return product.BlenderOutput{Stdout: []byte("Blender 4.2.1 LTS\n")}, nil
	}
	return product.BlenderOutput{}, nil
}
func TestBlenderHTTPFourSourceMethodsAndAuthority(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	bus, _ := events.NewBus(16)
	defer bus.Close()
	dir := t.TempDir()
	bin := filepath.Join(dir, "binary")
	os.WriteFile(bin, []byte("not an executable"), 0600)
	path := filepath.Join(dir, "scene.json")
	os.WriteFile(path, []byte(`{"type":"otto-scene3d","version":1,"objects":[]}`), 0600)
	att, e := f.repo.CreateAttachment(context.Background(), productrepo.NewAttachment{WorkspaceID: "ws", StoryID: "ours", Filename: "bad\"\r\n/name\\scene.json", StoragePath: "scene.json", Mime: product.DesignScene3D.MIME(), Kind: "design", Source: "user", CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	empty := ""
	svc, e := product.NewBlenderService(product.BlenderOptions{Store: f.store, Repository: f.repo, Events: bus, DataDir: dir, Lifecycle: context.Background(), Paths: product.BlenderPaths{Override: &bin, SearchPath: &empty, Bundle: ""}, Executor: blenderHTTPExecutor{}})
	if e != nil {
		t.Fatal(e)
	}
	defer svc.Close(context.Background())
	o := f.h.o
	o.Blender = svc
	f.h, e = New(o)
	if e != nil {
		t.Fatal(e)
	}
	script := "/api/v1/product/stories/ours/design/" + att.ID + "/blender-script"
	render := "/api/v1/product/stories/ours/design/" + att.ID + "/blender-render"
	for _, c := range []struct{ m, p string }{{"GET", "/api/v1/product/design/blender"}, {"GET", "/api/v1/product/design/jobs/missing"}, {"GET", script}, {"POST", render}} {
		if w := f.req(t, "", c.m, c.p); w.Code != 401 {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
	if w := f.req(t, "view", "GET", "/api/v1/product/design/blender"); w.Code != 200 || !strings.Contains(w.Body.String(), `"version":"4.2.1"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.req(t, "view", "GET", script); w.Code != 200 || w.Header().Get("Content-Type") != "text/x-python; charset=utf-8" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Disposition") != `attachment; filename="bad____name_scene.blender.py"` || !strings.Contains(w.Body.String(), "scene.glb") {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	if w := f.req(t, "bob", "GET", script); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.req(t, "view", "POST", render); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.req(t, "view", "HEAD", script); w.Code != 403 || w.Body.Len() != 0 {
		t.Fatal("HEAD feature remains Edit", w.Code, w.Body.String())
	}
	w := f.req(t, "alice", "POST", render)
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	id := strings.TrimSuffix(strings.TrimPrefix(w.Body.String(), `{"id":"`), `"}`)
	job := "/api/v1/product/design/jobs/" + id
	deadline := time.Now().Add(time.Second)
	for {
		w = f.req(t, "view", "GET", job)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), `"status":"error"`) {
			if !strings.Contains(w.Body.String(), "produced neither render.png nor scene.glb") || strings.Contains(w.Body.String(), "workspace_id") {
				t.Fatal(w.Body.String())
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job pending")
		}
		time.Sleep(time.Millisecond)
	}
	if w = f.req(t, "bob", "GET", job); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.req(t, "alice", "DELETE", script); w.Code != 405 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.req(t, "alice", "HEAD", script); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}
