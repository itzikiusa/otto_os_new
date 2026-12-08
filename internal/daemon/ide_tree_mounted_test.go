package daemon

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/state"
)

func TestMountedIDELocalTreeAndFileOpen(t *testing.T) {
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
	_, token := seedAccount(t, f, "tree-root", true)
	root := filepath.Join(home, "work")
	child := filepath.Join(root, "src-עברית")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{filepath.Join(root, "Makefile"): "VAR := ok\n", filepath.Join(root, ".hidden"): "hidden", filepath.Join(child, "main.go"): "package main\n"} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	query := url.Values{"kind": {"local"}, "root": {root}, "path": {""}, "paths": {`["src-עברית","src-עברית","escape"]`}}
	const tree = "/api/v1/ide/fs/tree?"
	r := call(t, f.app.handler, "GET", tree+query.Encode(), "", token, nil)
	status(t, r, 200)
	body := jsonBody(t, r)
	entries := body["entries"].([]any)
	listings := body["listings"].([]any)
	if len(entries) != 2 || entries[0].(map[string]any)["name"] != "src-עברית" || entries[1].(map[string]any)["name"] != "Makefile" || body["parent"] != nil || len(listings) != 1 {
		t.Fatal(r.Body.String())
	}
	listing := listings[0].(map[string]any)
	file := listing["entries"].([]any)[0].(map[string]any)
	if listing["path"] != "src-עברית" || file["name"] != "main.go" || file["language"] != "go" {
		t.Fatal(r.Body.String())
	}
	fileURL := "/api/v1/ide/fs/file?" + url.Values{"root": {root}, "path": {file["path"].(string)}}.Encode()
	opened := call(t, f.app.handler, "GET", fileURL, "", token, nil)
	status(t, opened, 200)
	if jsonBody(t, opened)["content"] != "package main\n" {
		t.Fatal(opened.Body.String())
	}
	query.Del("paths")
	query.Set("limit", "1")
	query.Set("offset", "1")
	r = call(t, f.app.handler, "GET", tree+query.Encode(), "", token, nil)
	status(t, r, 200)
	if jsonBody(t, r)["entries"].([]any)[0].(map[string]any)["name"] != "Makefile" {
		t.Fatal(r.Body.String())
	}
	query.Set("path", "escape")
	status(t, call(t, f.app.handler, "GET", tree+query.Encode(), "", token, nil), 403)
}
