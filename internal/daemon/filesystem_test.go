package daemon

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/auth"
	"otto/internal/state"
)

func TestIntegratedFilesystemOnboardingValidationAndScopes(t *testing.T) {
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
	root, token := seedAccount(t, f, "root", true)
	_, outsider := seedAccount(t, f, "outside", false)
	folder := filepath.Join(home, "workspace")
	if e := os.Mkdir(folder, 0700); e != nil {
		t.Fatal(e)
	}
	endpoint := "/api/v1/fs/stat?path=" + url.QueryEscape(folder)
	status(t, call(t, f.app.handler, "GET", endpoint, "", "", nil), 401)
	status(t, call(t, f.app.handler, "GET", endpoint, "", outsider, nil), 403)
	w := call(t, f.app.handler, "GET", endpoint, "", token, nil)
	status(t, w, 200)
	if jsonBody(t, w)["is_dir"] != true {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.app.handler, "HEAD", endpoint, "", token, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal(w.Header(), w.Body.String())
	}
	status(t, call(t, f.app.handler, "POST", endpoint, "", "", nil), 405)
	mcp, e := auth.New(f.store).IssueMCPToken(context.Background(), root.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", endpoint, "", mcp, nil), 403)
	if _, e = f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES ('fs-agent','scratch','agent','claude','Agent','exited',?,?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','{}')`, home, root.ID); e != nil {
		t.Fatal(e)
	}
	managed, _, e := auth.New(f.store).IssueSessionAPIToken(context.Background(), root.ID, "fs-agent")
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", endpoint, "", managed, nil), 403)
}
