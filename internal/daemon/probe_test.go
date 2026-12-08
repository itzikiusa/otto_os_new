package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/connectionruntime"
	"otto/internal/secrets"
	"otto/internal/sshplan"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestIntegratedCLIProbeMissingTargetUsesActualRuntime(t *testing.T) {
	f := integrated(t, nil)
	root, token := seedAccount(t, f, "probe-root", true)
	w, e := workspaces.New(f.store).Create(context.Background(), "Probe", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	response := call(t, f.app.handler, "POST", "/api/v1/connections/unsaved/test", `{"workspace_id":"`+w.ID+`","kind":"ssh","params":{}}`, token, nil)
	status(t, response, 200)
	body := jsonBody(t, response)
	if body["ok"] != false || !strings.Contains(body["message"].(string), "nothing to test") || body["latency_ms"] != nil {
		t.Fatal(body)
	}
}

func TestIntegratedSavedAndUnsavedProbePlanUsesOwnedCredentialsAndHomeConfig(t *testing.T) {
	home := t.TempDir()
	if e := os.Mkdir(filepath.Join(home, ".ssh"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("ServerAliveInterval 33\n"), 0600); e != nil {
		t.Fatal(e)
	}
	vault := secrets.NewFileStore(t.TempDir())
	calls := 0
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.Secrets = vault
		o.ProbeExecutor = connectionruntime.ExecutorFunc(func(ctx context.Context, s sshplan.CommandSpec, input []byte) (connectionruntime.Output, error) {
			calls++
			if s.Program != "ssh" || !strings.Contains(strings.Join(s.Args, " "), "BatchMode=yes") || strings.Contains(strings.Join(s.Args, " "), "ServerAliveInterval=15") || len(input) != 0 {
				t.Fatal(s, string(input))
			}
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("source probe timeout missing")
			}
			return connectionruntime.Output{ExitCode: 0}, nil
		})
	})
	root, token := seedAccount(t, f, "saved-probe-root", true)
	_, outside := seedAccount(t, f, "saved-probe-outside", false)
	w, e := workspaces.New(f.store).Create(context.Background(), "Probes", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	collection := "/api/v1/workspaces/" + w.ID + "/connections"
	response := call(t, f.app.handler, "POST", collection, `{"name":"SSH Probe","kind":"ssh","params":{"host":"synthetic.invalid","user":"fixture"},"secret":"temporary fixture"}`, token, nil)
	status(t, response, 200)
	id := jsonBody(t, response)["id"].(string)
	status(t, call(t, f.app.handler, "POST", "/api/v1/connections/"+id+"/test", "", outside, nil), 403)
	if calls != 0 {
		t.Fatal("probe ran before authorization")
	}
	response = call(t, f.app.handler, "POST", "/api/v1/connections/"+id+"/test", "", token, nil)
	status(t, response, 200)
	if jsonBody(t, response)["ok"] != true {
		t.Fatal(response.Body.String())
	}
	response = call(t, f.app.handler, "POST", "/api/v1/connections/unsaved/test", `{"workspace_id":"`+w.ID+`","kind":"ssh","params":{"host":"synthetic.invalid"}}`, token, nil)
	status(t, response, 200)
	if jsonBody(t, response)["ok"] != true || calls != 2 {
		t.Fatal(response.Body.String(), calls)
	}
	var lastOpened *string
	if e = f.store.Reader.QueryRow("SELECT last_opened_at FROM connections WHERE id=?", id).Scan(&lastOpened); e != nil || lastOpened != nil {
		t.Fatal("test probe changed last_opened_at", lastOpened, e)
	}
}
