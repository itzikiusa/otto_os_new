package daemon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/access"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedIDELocalNewFolder(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.Environment = append(o.Environment, "OTTO_SCRATCHES_HOME="+filepath.Join(home, "fixture", "Scratches"))
	})
	owner, _ := seedAccount(t, f, "folder-owner", true)
	editor, editorToken := seedAccount(t, f, "folder-editor", false)
	viewer, viewerToken := seedAccount(t, f, "folder-viewer", false)
	project, outside := filepath.Join(home, "fixture"), filepath.Join(home, "outside")
	for _, dir := range []string{project, outside, filepath.Join(project, "readonly"), filepath.Join(project, "readonly", "existing")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	readonly := filepath.Join(project, "readonly")
	if err := os.WriteFile(filepath.Join(readonly, "existing", "keep.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(readonly, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(readonly, 0700) })
	if err := os.WriteFile(filepath.Join(project, "occupied"), []byte("original"), 0640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, "external-link")); err != nil {
		t.Fatal(err)
	}
	// Compare with a normal mkdir in the same project without changing umask.
	modeReference := filepath.Join(project, "mode-reference")
	if err := os.Mkdir(modeReference, 0777); err != nil {
		t.Fatal(err)
	}
	reference, err := os.Stat(modeReference)
	if err != nil {
		t.Fatal(err)
	}

	ws := workspaces.New(f.store)
	workspace, err := ws.Create(ctx, "Folder workspace", project, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	for id, role := range map[string]workspaces.Role{editor.ID: workspaces.Editor, viewer.ID: workspaces.Viewer} {
		if err := ws.SetMember(ctx, workspace.ID, id, role); err != nil {
			t.Fatal(err)
		}
		if err := f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}

	makeEntry := func(token, kind, root, op, path string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"target": map[string]any{"kind": kind, "root": root, "workspace_id": workspace.ID,
				"additional_roots": []string{outside}},
			"op": op, "path": path, "local_history_enabled": true, "local_history_retention_days": 14,
		})
		if err != nil {
			t.Fatal(err)
		}
		return call(t, f.app.handler, "POST", "/api/v1/ide/fs/mutate", string(body), token, nil)
	}
	makeFolder := func(token, kind, path string) *httptest.ResponseRecorder {
		t.Helper()
		return makeEntry(token, kind, project, "mkdir", path)
	}
	assertFolder := func(response *httptest.ResponseRecorder, path string) {
		t.Helper()
		status(t, response, 200)
		if body := jsonBody(t, response); body["ok"] != true || body["path"] != path {
			t.Fatal(response.Body.String())
		}
	}

	folder := filepath.Join(project, "pkg", "handlers")
	assertFolder(makeFolder(editorToken, "local", folder), folder)
	before, err := os.Stat(folder)
	if err != nil || !before.IsDir() || before.Mode().Perm() != reference.Mode().Perm() {
		t.Fatalf("new folder or umask mismatch: %v %v", before, err)
	}
	assertFolder(makeFolder(editorToken, "local", "pkg/handlers"), folder)
	after, err := os.Stat(folder)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("repeat mkdir replaced existing directory: %v %v", after, err)
	}
	assertFolder(makeFolder(editorToken, "local", "readonly/existing"), filepath.Join(readonly, "existing"))
	for _, tc := range []struct {
		token, kind, path string
		code              int
	}{
		{"", "local", "denied-no-auth", 401},
		{editorToken, "local", project, 400},
		{viewerToken, "local", "pkg/handlers", 403},
		{viewerToken, "local", "denied-viewer", 403},
		{editorToken, "local", "occupied", 409},
		{editorToken, "local", "external-link", 409},
		{editorToken, "local", "external-link/escaped", 403},
		{editorToken, "local", "readonly/new", 403},
		{editorToken, "local", ".git/hooks/new", 403},
		{editorToken, "ssh", "denied-remote", 404},
	} {
		status(t, makeFolder(tc.token, tc.kind, tc.path), tc.code)
	}
	for name, expected := range map[string]string{
		filepath.Join(project, "occupied"):              "original",
		filepath.Join(readonly, "existing", "keep.txt"): "keep",
	} {
		bytes, err := os.ReadFile(name)
		if err != nil || string(bytes) != expected {
			t.Fatalf("%s: %q %v", name, bytes, err)
		}
	}
	for _, name := range []string{filepath.Join(outside, "escaped"), filepath.Join(readonly, "new"), filepath.Join(project, ".git")} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Fatalf("denied request affected %s: %v", name, err)
		}
	}

	// Even before its first use, Scratch storage belongs to the specialized route.
	scratchHome := filepath.Join(project, "Scratches")
	status(t, makeFolder(editorToken, "local", filepath.Join(scratchHome, "denied-folder")), 404)
	status(t, makeEntry(editorToken, "local", project, "create_file", filepath.Join(scratchHome, "denied.txt")), 404)
	if _, err := os.Lstat(scratchHome); !os.IsNotExist(err) {
		t.Fatalf("ordinary create initialized Scratch storage: %v", err)
	}
	scratch := call(t, f.app.handler, "GET", "/api/v1/scratches", "", editorToken, nil)
	status(t, scratch, 200)
	scratchRoot := jsonBody(t, scratch)["root"].(string)
	scratchFolder := filepath.Join(scratchRoot, "denied-folder")
	status(t, makeFolder(editorToken, "local", scratchFolder), 404)
	status(t, makeEntry(editorToken, "local", scratchRoot, "mkdir", "denied-folder"), 404)
	if _, err := os.Lstat(scratchFolder); !os.IsNotExist(err) {
		t.Fatalf("mkdir affected Scratch storage: %v", err)
	}

	treeURL := "/api/v1/ide/fs/tree?" + url.Values{"root": {project}, "path": {filepath.Dir(folder)}}.Encode()
	tree := call(t, f.app.handler, "GET", treeURL, "", editorToken, nil)
	status(t, tree, 200)
	entries := jsonBody(t, tree)["entries"].([]any)
	if len(entries) != 1 {
		t.Fatal(tree.Body.String())
	}
	entry := entries[0].(map[string]any)
	if entry["name"] != "handlers" || entry["kind"] != "dir" || entry["path"] != folder {
		t.Fatal(tree.Body.String())
	}
}
