package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedIDELocalWorkspaceFileRead(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
	owner, ownerToken := seedAccount(t, f, "ide-root", true)
	viewer, viewerToken := seedAccount(t, f, "ide-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "ide-outsider", false)
	project := filepath.Join(home, "project")
	private := filepath.Join(home, "sibling")
	for _, folder := range []string{project, private} {
		if err := os.Mkdir(folder, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const content = "APP_NAME := ordinary_λ\n# second line\n"
	const name = "Makefile"
	file := filepath.Join(project, name)
	outsideFile := filepath.Join(private, "control.txt")
	for path, data := range map[string]string{file: content, outsideFile: "outside fixture", filepath.Join(project, ".env"): "synthetic secret"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outsideFile, filepath.Join(project, "outside-link")); err != nil {
		t.Fatal(err)
	}
	ws := workspaces.New(f.store)
	workspace, err := ws.Create(ctx, "IDE fixture", project, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = ws.SetMember(ctx, workspace.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{viewer.ID, outsider.ID} {
		if err = f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	readURL := func(path string) string {
		return "/api/v1/ide/fs/file?" + url.Values{"kind": {"local"}, "root": {project}, "path": {path}, "workspace_id": {workspace.ID}}.Encode()
	}
	for _, path := range []string{file, name, (&url.URL{Scheme: "file", Path: file}).String()} {
		w := call(t, f.app.handler, "GET", readURL(path), "", viewerToken, nil)
		status(t, w, 200)
		body := jsonBody(t, w)
		sum := sha256.Sum256([]byte(content))
		canonical, err := filepath.EvalSymlinks(file)
		if err != nil {
			t.Fatal(err)
		}
		if body["path"] != canonical || body["language"] != "makefile" || body["content"] != content ||
			body["sha256"] != hex.EncodeToString(sum[:]) || body["size"] != float64(len(content)) || body["line_count"] != float64(2) ||
			body["read_only"] != false || body["binary"] != false || body["truncated"] != false {
			t.Fatal(w.Body.String())
		}
	}
	for _, tc := range []struct {
		path, token string
		code        int
	}{
		{readURL(name), "", 401}, {readURL(name), outsiderToken, 403}, {readURL(".env"), viewerToken, 403},
		{readURL("outside-link"), ownerToken, 403}, {readURL(outsideFile), ownerToken, 403},
		{readURL("missing.txt"), viewerToken, 404}, {readURL(name) + "&path=other", ownerToken, 400},
		{strings.Replace(readURL(name), "kind=local", "kind=ssh", 1), ownerToken, 400},
	} {
		t.Run(fmt.Sprintf("%d-%s", tc.code, url.QueryEscape(tc.path)), func(t *testing.T) {
			status(t, call(t, f.app.handler, "GET", tc.path, "", tc.token, nil), tc.code)
		})
	}
	head := call(t, f.app.handler, "HEAD", readURL(name), "", viewerToken, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal(head.Header(), head.Body.String())
	}
	for _, route := range []string{"/api/v1/fs/browse?files=true&path=" + url.QueryEscape(project), "/api/v1/fs/read?path=" + url.QueryEscape(file)} {
		status(t, call(t, f.app.handler, "GET", route, "", viewerToken, nil), 200)
	}
}
