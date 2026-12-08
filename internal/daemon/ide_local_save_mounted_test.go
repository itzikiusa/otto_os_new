package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedIDELocalWorkspaceSave(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
	owner, ownerToken := seedAccount(t, f, "save-root", true)
	editor, editorToken := seedAccount(t, f, "save-editor", false)
	viewer, viewerToken := seedAccount(t, f, "save-viewer", false)
	other, otherToken := seedAccount(t, f, "save-other", false)
	project, private := filepath.Join(home, "fixture"), filepath.Join(home, "unshared")
	for _, dir := range []string{project, private, filepath.Join(project, ".git")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const before = "first = λ\r\nsecond = é\r\n"
	const after = "first = שלום\r\nsecond = عربي\r\n"
	const name = "src-עברית-عربي.txt"
	file := filepath.Join(project, name)
	escaped := filepath.Join(private, "outside")
	for path, data := range map[string]string{
		file: before, filepath.Join(project, "mode.txt"): before, filepath.Join(project, "binary.txt"): "a\x00b",
		filepath.Join(project, "invalid.txt"): "\xff", filepath.Join(project, "deleted.txt"): before,
		filepath.Join(project, ".git", "config"): before, filepath.Join(project, ".env"): before, escaped: before,
	} {
		if err := os.WriteFile(path, []byte(data), 0640); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(file, 0640); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0640 {
		t.Fatalf("initial mode: %v, %v", info, err)
	}
	if err := os.Chmod(filepath.Join(project, "mode.txt"), 0440); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "large.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(project, "large.txt"), 4*1024*1024+1); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(escaped, filepath.Join(project, "escape")); err != nil {
		t.Fatal(err)
	}
	ws := workspaces.New(f.store)
	workspace, err := ws.Create(ctx, "Save workspace", project, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ws.Create(ctx, "Another workspace", private, other.ID); err != nil {
		t.Fatal(err)
	}
	for id, role := range map[string]workspaces.Role{editor.ID: workspaces.Editor, viewer.ID: workspaces.Viewer} {
		if err = ws.SetMember(ctx, workspace.ID, id, role); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{editor.ID, viewer.ID, other.ID} {
		if err = f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	const route = "/api/v1/ide/fs/file"
	read := func(path, token string) string {
		r := call(t, f.app.handler, "GET", route+"?"+url.Values{"root": {project}, "path": {path}}.Encode(), "", token, nil)
		status(t, r, 200)
		return jsonBody(t, r)["sha256"].(string)
	}
	request := func(root, path, content, expected string) string {
		t.Helper()
		data, err := json.Marshal(map[string]any{
			"target": map[string]any{"kind": "local", "root": root, "workspace_id": workspace.ID, "project_folders": []string{project}},
			"path":   path, "content": content, "expected_sha256": expected, "local_history_enabled": true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	base := read(name, editorToken)
	saved := call(t, f.app.handler, "PUT", route, request(project, name, after, strings.ToUpper(base)), editorToken, nil)
	status(t, saved, 200)
	data := jsonBody(t, saved)
	sum := sha256.Sum256([]byte(after))
	digest := hex.EncodeToString(sum[:])
	if data["size"] != float64(len(after)) || data["sha256"] != digest || read(name, editorToken) != digest {
		t.Fatal(saved.Body.String())
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0640 {
		t.Fatal(info, err)
	}
	stale := call(t, f.app.handler, "PUT", route, request(project, name, "stale", base), editorToken, nil)
	status(t, stale, 409)
	if !strings.Contains(stale.Body.String(), base) || !strings.Contains(stale.Body.String(), digest) {
		t.Fatal(stale.Body.String())
	}
	for _, tc := range []struct {
		root, path, token string
		code              int
	}{
		{project, name, "", 401}, {project, name, viewerToken, 403}, {project, name, otherToken, 403},
		{private, "outside", editorToken, 403}, {project, "escape", ownerToken, 403},
		{project, "mode.txt", editorToken, 403}, {project, "binary.txt", editorToken, 403},
		{project, "invalid.txt", editorToken, 403}, {project, "large.txt", editorToken, 409},
		{project, ".git/config", editorToken, 403}, {project, ".env", editorToken, 403},
	} {
		status(t, call(t, f.app.handler, "PUT", route, request(tc.root, tc.path, "refused", ""), tc.token, nil), tc.code)
	}
	deletedBase := read("deleted.txt", editorToken)
	if err := os.Remove(filepath.Join(project, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "PUT", route, request(project, "deleted.txt", "refused", deletedBase), editorToken, nil), 409)
	if _, err := os.Stat(filepath.Join(project, "deleted.txt")); !os.IsNotExist(err) {
		t.Fatal("deleted buffer was recreated", err)
	}
	for path, want := range map[string]string{file: after, escaped: before, filepath.Join(project, ".git", "config"): before} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatal(path, err, string(got))
		}
	}
	if stages, err := filepath.Glob(filepath.Join(project, ".otto-save-*")); err != nil || len(stages) != 0 {
		t.Fatal(stages, err)
	}
}
