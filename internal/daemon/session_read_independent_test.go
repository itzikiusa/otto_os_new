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

func TestIndependentSessionSlashUsesRawCapturedSourceHOMEAndNestedCWD(t *testing.T) {
	rawHome, selectedHome, cwd, nested := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	write := func(path, body string) {
		t.Helper()
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(path, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(filepath.Join(rawHome, ".claude/commands/raw-home.md"), "raw source home")
	write(filepath.Join(selectedHome, ".claude/commands/selected-home.md"), "selected application home")
	write(filepath.Join(nested, ".claude/commands/nested-project.md"), "nested source cwd")
	environment := []string{"HOME=" + rawHome}
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return selectedHome, true }
		o.Environment = environment
	})
	u, token := seedAccount(t, f, "slash-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Private", cwd, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	meta, _ := json.Marshal(map[string]string{"nested_provider": "claude", "nested_cwd": nested})
	row, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "shell", Title: "offline", CWD: cwd, CreatedBy: u.ID, Meta: meta})
	if e != nil {
		t.Fatal(e)
	}
	if e = sessionsrepo.New(f.store).SetMeta(context.Background(), row.ID, meta); e != nil {
		t.Fatal(e)
	}
	// Mutating caller-owned environment must not retarget an admitted app.
	environment[0] = "HOME=" + selectedHome
	w := call(t, f.app.handler, "GET", "/api/v1/sessions/"+row.ID+"/slash-commands", "", token, nil)
	status(t, w, 200)
	for _, want := range []string{`"name":"raw-home"`, `"name":"nested-project"`, `"name":"compact"`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Error("missing source command", want, w.Body.String())
		}
	}
	if strings.Contains(w.Body.String(), `"name":"selected-home"`) {
		t.Error("selected application Home replaced source HOME", w.Body.String())
	}
}

func TestIndependentSessionAuxReadRejectsAfterApplicationClose(t *testing.T) {
	cwd := t.TempDir()
	f := integrated(t, nil)
	u, token := seedAccount(t, f, "closed-read-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Private", cwd, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "shell", Title: "offline", CWD: cwd, CreatedBy: u.ID, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	f.app.Close()
	w := call(t, f.app.handler, "GET", "/api/v1/sessions/"+row.ID+"/network", "", token, nil)
	if w.Code == 200 {
		t.Fatal("new auxiliary request admitted after application.Close", w.Body.String())
	}
}
