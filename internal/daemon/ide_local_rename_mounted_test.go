//go:build darwin || linux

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

func TestMountedIDELocalRenameFile(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
	})
	owner, ownerToken := seedAccount(t, f, "rename-owner", true)
	editor, editorToken := seedAccount(t, f, "rename-editor", false)
	viewer, viewerToken := seedAccount(t, f, "rename-viewer", false)
	project, outside := filepath.Join(home, "fixture"), filepath.Join(home, "outside")
	for _, dir := range []string{project, outside, filepath.Join(project, "other"), filepath.Join(project, "readonly"), filepath.Join(project, ".git")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"before-λ.txt": "original bytes", "occupied.txt": "destination owner",
		"readonly/source.txt": "read-only parent", ".git/config": "control file",
	} {
		if err := os.WriteFile(filepath.Join(project, name), []byte(content), 0640); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(project, "readonly"), 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(project, "readonly"), 0700) })
	if err := os.Symlink("before-λ.txt", filepath.Join(project, "source-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "absent"), filepath.Join(project, "destination-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, "escape")); err != nil {
		t.Fatal(err)
	}
	ws := workspaces.New(f.store)
	workspace, err := ws.Create(ctx, "Rename workspace", project, owner.ID)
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

	const route = "/api/v1/ide/fs/mutate"
	renameWithHistory := func(source, destination, kind, token string, history *bool) *httptest.ResponseRecorder {
		t.Helper()
		payload := map[string]any{
			"target": map[string]any{
				"kind": kind, "root": project, "workspace_id": workspace.ID,
				"additional_roots": []string{outside},
			},
			"op": "rename", "path": source, "dest_path": destination, "local_history_retention_days": 14,
		}
		if history != nil {
			payload["local_history_enabled"] = *history
		}
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		return call(t, f.app.handler, "POST", route, string(body), token, nil)
	}
	disabled := false
	rename := func(source, destination, kind, token string) *httptest.ResponseRecorder {
		t.Helper()
		return renameWithHistory(source, destination, kind, token, &disabled)
	}
	assertBytes := func(name, expected string) {
		t.Helper()
		contents, err := os.ReadFile(filepath.Join(project, name))
		if err != nil || string(contents) != expected {
			t.Fatalf("%s: %q, %v", name, contents, err)
		}
	}
	for _, tc := range []struct {
		source, destination, kind, token string
		code                             int
	}{
		{"before-λ.txt", "unauth", "local", "", 401},
		{"before-λ.txt", "viewer", "local", viewerToken, 403},
		{project, "new-root", "local", ownerToken, 403},
		{"before-λ.txt", "", "local", editorToken, 400},
		{"before-λ.txt", "occupied.txt", "local", editorToken, 409},
		{"before-λ.txt", "destination-link", "local", editorToken, 409},
		{"before-λ.txt", "escape/no.txt", "local", ownerToken, 403},
		{"before-λ.txt", "other/no.txt", "local", editorToken, 400},
		{"before-λ.txt", ".env", "local", editorToken, 403},
		{".git/config", ".git/moved", "local", editorToken, 403},
		{"readonly/source.txt", "readonly/no.txt", "local", ownerToken, 403},
		{"source-link", "no-follow.txt", "local", ownerToken, 400},
		{"other", "no-directory", "local", ownerToken, 400},
		{"before-λ.txt", "no-remote", "ssh", ownerToken, 404},
	} {
		status(t, rename(tc.source, tc.destination, tc.kind, tc.token), tc.code)
	}
	assertBytes("before-λ.txt", "original bytes")
	assertBytes("occupied.txt", "destination owner")
	assertBytes(".git/config", "control file")
	if _, err := os.Lstat(filepath.Join(outside, "no.txt")); !os.IsNotExist(err) {
		t.Fatalf("outside file mutated: %v", err)
	}

	before, err := os.Stat(filepath.Join(project, "before-λ.txt"))
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(project, "after-é.txt")
	result := renameWithHistory(filepath.Join(project, "before-λ.txt"), destination, "local", editorToken, nil)
	status(t, result, 200)
	if body := jsonBody(t, result); body["ok"] != true || body["path"] != destination {
		t.Fatal(result.Body.String())
	}
	if _, err := os.Lstat(filepath.Join(project, "before-λ.txt")); !os.IsNotExist(err) {
		t.Fatalf("source still present: %v", err)
	}
	after, err := os.Stat(destination)
	if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() {
		t.Fatalf("rename did not preserve the regular file: %v, %v", after, err)
	}
	assertBytes("after-é.txt", "original bytes")
	status(t, rename("before-λ.txt", "not-replayed.txt", "local", editorToken), 404)

	read := call(t, f.app.handler, "GET", "/api/v1/ide/fs/file?"+url.Values{"root": {project}, "path": {destination}}.Encode(), "", editorToken, nil)
	status(t, read, 200)
	if jsonBody(t, read)["content"] != "original bytes" {
		t.Fatal(read.Body.String())
	}

	history := func(path string) []any {
		t.Helper()
		query := url.Values{"root": {project}, "path": {path}}.Encode()
		res := call(t, f.app.handler, "GET", "/api/v1/ide/history/list?"+query, "", editorToken, nil)
		status(t, res, 200)
		entries, ok := jsonBody(t, res)["entries"].([]any)
		if !ok {
			t.Fatal(res.Body.String())
		}
		return entries
	}
	entries := history(destination)
	if len(entries) != 1 {
		t.Fatalf("default history did not record one rename: %v", entries)
	}
	entry := entries[0].(map[string]any)
	if entry["event_kind"] != "renamed" || entry["label"] != "Renamed" || entry["path"] != destination {
		t.Fatalf("unexpected destination history entry: %v", entry)
	}
	query := url.Values{"root": {project}, "id": {entry["id"].(string)}}.Encode()
	res := call(t, f.app.handler, "GET", "/api/v1/ide/history/entry?"+query, "", editorToken, nil)
	status(t, res, 200)
	if jsonBody(t, res)["content"] != "original bytes" {
		t.Fatal(res.Body.String())
	}
	caseName := "After-é.txt"
	status(t, rename("after-é.txt", caseName, "local", editorToken), 200)
	if names, err := os.ReadDir(project); err != nil {
		t.Fatal(err)
	} else {
		for _, name := range names {
			if name.Name() == "after-é.txt" {
				t.Fatal("case-only rename kept the old directory spelling")
			}
		}
	}
	assertBytes(caseName, "original bytes")
	status(t, rename(caseName, "history-disabled.txt", "local", editorToken), 200)
	if entries := history("history-disabled.txt"); len(entries) != 0 {
		t.Fatalf("opt-out history recorded a rename: %v", entries)
	}
}
