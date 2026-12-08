package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"otto/internal/access"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Follow the mounted rc.6 New File requests through the same daemon handler.
func TestMountedIDELocalCreateFile(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.Environment = append(o.Environment, "OTTO_SCRATCHES_HOME="+filepath.Join(home, "fixture", "Scratches"))
	})
	owner, ownerToken := seedAccount(t, f, "create-owner", true)
	editor, editorToken := seedAccount(t, f, "create-editor", false)
	viewer, viewerToken := seedAccount(t, f, "create-viewer", false)
	guest, guestToken := seedAccount(t, f, "create-outsider", false)
	project, outside := filepath.Join(home, "fixture"), filepath.Join(home, "other")
	for _, dir := range []string{project, outside, filepath.Join(project, "readonly"), filepath.Join(project, "inside")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	outside, err = filepath.EvalSymlinks(outside)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(project, "readonly"), 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(project, "readonly"), 0700) })
	if err := os.Symlink(outside, filepath.Join(project, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("inside", filepath.Join(project, "existing-alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "missing"), filepath.Join(project, "leaf-link")); err != nil {
		t.Fatal(err)
	}
	ws := workspaces.New(f.store)
	workspace, err := ws.Create(ctx, "Create workspace", project, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ws.Create(ctx, "Other workspace", outside, guest.ID); err != nil {
		t.Fatal(err)
	}
	for id, role := range map[string]workspaces.Role{editor.ID: workspaces.Editor, viewer.ID: workspaces.Viewer} {
		if err = ws.SetMember(ctx, workspace.ID, id, role); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{editor.ID, viewer.ID, guest.ID} {
		if err := f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}

	const route = "/api/v1/ide/fs/mutate"
	const fileRoute = "/api/v1/ide/fs/file"
	const treeRoute = "/api/v1/ide/fs/tree"
	target := func(kind, root string) map[string]any {
		return map[string]any{
			"kind": kind, "root": root, "workspace_id": workspace.ID,
			"additional_roots": []string{outside}, "project_folders": []string{project, outside},
		}
	}
	payload := func(value map[string]any) string {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	create := func(kind, root, op, path string) string {
		return payload(map[string]any{
			"target": target(kind, root), "op": op, "path": path,
			"local_history_enabled": false, "local_history_retention_days": 14,
		})
	}
	fileURL := func(path string) string {
		return fileRoute + "?" + url.Values{"root": {project}, "path": {path}}.Encode()
	}
	assertBytes := func(path, want string) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("%s: bytes %q, error %v", path, got, err)
		}
	}

	// Match the installed starter-template sequence with actual nested paths.
	path := filepath.Join(project, "nested", "λ", "main.go")
	created := call(t, f.app.handler, "POST", route, create("local", project, "create_file", path), editorToken, nil)
	status(t, created, 200)
	if body := jsonBody(t, created); body["ok"] != true || body["path"] != path {
		t.Fatal(created.Body.String())
	}
	assertBytes(path, "")
	digest := sha256.Sum256(nil)
	empty := hex.EncodeToString(digest[:])
	r := call(t, f.app.handler, "GET", fileURL(path), "", editorToken, nil)
	status(t, r, 200)
	if body := jsonBody(t, r); body["sha256"] != empty || body["content"] != "" {
		t.Fatal(r.Body.String())
	}
	template := "package main\n\nfunc main() {\n}\n"
	put := func(path, content string) string {
		return payload(map[string]any{
			"target": target("local", project), "path": path, "content": content,
			"expected_sha256": empty, "create_dirs": false, "local_history_enabled": false,
		})
	}
	status(t, call(t, f.app.handler, "PUT", fileRoute, put(path, template), editorToken, nil), 200)
	status(t, call(t, f.app.handler, "POST", route, create("local", project, "create_file", path), editorToken, nil), 409)
	assertBytes(path, template)

	tree := call(t, f.app.handler, "GET", treeRoute+"?"+url.Values{"root": {project}, "path": {filepath.Dir(path)}}.Encode(), "", editorToken, nil)
	status(t, tree, 200)
	entries, ok := jsonBody(t, tree)["entries"].([]any)
	if !ok || len(entries) != 1 || entries[0].(map[string]any)["path"] != path {
		t.Fatal(tree.Body.String())
	}
	r = call(t, f.app.handler, "GET", fileURL(path), "", editorToken, nil)
	status(t, r, 200)
	if jsonBody(t, r)["content"] != template {
		t.Fatal(r.Body.String())
	}

	// A typed in-root alias resolves to the same authorized directory, and a URI
	// names the existing local directory without changing writer authority.
	aliasURI := (&url.URL{Scheme: "file", Path: filepath.Join(project, "existing-alias", "note.txt")}).String()
	canonical := filepath.Join(project, "inside", "note.txt")
	r = call(t, f.app.handler, "POST", route, create("local", project, "create_file", aliasURI), ownerToken, nil)
	status(t, r, 200)
	if jsonBody(t, r)["path"] != canonical {
		t.Fatal(r.Body.String())
	}
	assertBytes(canonical, "")
	if err := os.WriteFile(canonical, []byte("external writer"), 0600); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "PUT", fileRoute, put(canonical, "stale template"), ownerToken, nil), 409)
	assertBytes(canonical, "external writer")

	for _, tc := range []struct {
		kind, root, path, token string
		status                  int
	}{
		{"local", project, "denied-unauth", "", 401},
		{"local", project, "denied-viewer", viewerToken, 403},
		{"local", project, "denied-outsider", guestToken, 403},
		{"local", outside, "workspace-id-is-not-authority", editorToken, 403},
		{"local", project, filepath.Join(outside, "forged-attached-root"), editorToken, 403},
		{"local", project, "escape/new/escape.txt", ownerToken, 403},
		{"local", project, "leaf-link", ownerToken, 409},
		{"local", project, "readonly/child/new.txt", ownerToken, 403},
		{"local", project, ".git/hooks/denied", editorToken, 403},
		{"local", project, ".env", editorToken, 403},
		{"local", project, "file://other-host/tmp/no.txt", ownerToken, 400},
		{"ssh", project, "denied-ssh", ownerToken, 404},
	} {
		status(t, call(t, f.app.handler, "POST", route, create(tc.kind, tc.root, "create_file", tc.path), tc.token, nil), tc.status)
	}
	status(t, call(t, f.app.handler, "POST", route, create("local", project, "delete", path), editorToken, nil), 404)
	assertBytes(path, template)
	for _, path := range []string{
		filepath.Join(project, ".git"), filepath.Join(project, ".env"), filepath.Join(project, "readonly", "child"),
		filepath.Join(outside, "new"), filepath.Join(outside, "missing"), filepath.Join(outside, "forged-attached-root"),
		filepath.Join(outside, "workspace-id-is-not-authority"),
	} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("refused request affected %s: %v", path, err)
		}
	}

	// A covering ordinary workspace cannot stand in for the selected Scratch target.
	scratchRoot := jsonBody(t, call(t, f.app.handler, "GET", "/api/v1/scratches", "", editorToken, nil))["root"].(string)
	scratchPath := filepath.Join(scratchRoot, "script.go")
	status(t, call(t, f.app.handler, "POST", route, create("local", project, "create_file", scratchPath), editorToken, nil), 404)
	if _, err := os.Lstat(scratchPath); !os.IsNotExist(err) {
		t.Fatalf("covering workspace touched Scratch path: %v", err)
	}
	status(t, call(t, f.app.handler, "POST", route, create("local", scratchRoot, "create_file", scratchPath), editorToken, nil), 200)
	if body, err := os.ReadFile(scratchPath); err != nil || !strings.HasPrefix(string(body), "package ") {
		t.Fatalf("Scratch path lost its Go template: %q, %v", body, err)
	}

	// Simultaneous create requests have one winner at the actual endpoint.
	const raced = "raced.txt"
	var wg sync.WaitGroup
	codes := make([]int, 2)
	body := create("local", project, "create_file", raced)
	for i := range codes {
		wg.Go(func() {
			request := httptest.NewRequest(http.MethodPost, route, strings.NewReader(body))
			request.Host = "localhost"
			request.RemoteAddr = "127.0.0.1:32123"
			request.Header.Set("Authorization", "Bearer "+editorToken)
			request.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			f.app.handler.ServeHTTP(res, request)
			codes[i] = res.Code
		})
	}
	wg.Wait()
	if !((codes[0] == 200 && codes[1] == 409) || (codes[0] == 409 && codes[1] == 200)) {
		t.Fatalf("competing creates: %v", codes)
	}
	assertBytes(filepath.Join(project, raced), "")
}
