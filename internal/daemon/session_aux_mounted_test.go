package daemon

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegratedSessionAuxReadRoutesUseActualManagerAndCapturedRoots(t *testing.T) {
	home, codex, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(cwd, ".claude/commands"), 0700)
	os.WriteFile(filepath.Join(cwd, ".claude/commands/hello.md"), []byte("# Private project command"), 0600)
	os.WriteFile(filepath.Join(cwd, "readme.md"), []byte("actual private session file"), 0600)
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.Environment = []string{"HOME=" + home, "CODEX_HOME=" + codex}
	})
	u, token := seedAccount(t, f, "session-read-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Read routes", cwd, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "private offline", CWD: cwd, CreatedBy: u.ID, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/sessions/" + row.ID
	for _, p := range []string{base + "/files/browse", base + "/files/read?path=readme.md", base + "/slash-commands", base + "/network"} {
		status(t, call(t, f.app.handler, "GET", p, "", "", nil), 401)
	}
	w := call(t, f.app.handler, "GET", base+"/files/read?path=readme.md", "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "actual private session file") {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.app.handler, "GET", base+"/slash-commands", "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"name":"hello"`) {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.app.handler, "GET", base+"/network", "", token, nil), 200)
	w = call(t, f.app.handler, "HEAD", base+"/files/read?path=readme.md", "", token, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal(w.Body.String(), w.Header())
	}
	f.app.Close()
	if _, e := sessionsrepo.New(f.store).Get(context.Background(), row.ID); e != nil {
		t.Fatal("closed borrowedStore", e)
	}
}
