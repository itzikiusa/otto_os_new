package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedIDENotebookRegisteredKernelsAndScratchReopen(t *testing.T) {
	ctx := context.Background()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "notebook-release.db")
	ledger := seedMCPReleaseProfile(t, db, func(*sql.Tx) error { return nil })
	store, err := state.OpenExistingProfile(ctx, db, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	options := privateFixtureBootOptions(t)
	options.Environment = []string{"HOME=" + home, "PATH="}
	options.Home = func() (string, bool) { return home, true }
	options.apiOrigin = "http://127.0.0.1:1" // Identity only; this fixture uses direct HTTP recorders.
	app, err := newApplication(ctx, store, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	f := &bootFixture{app, store, options}
	owner, token := seedAccount(t, f, "notebook-scratch-owner", false)
	outsider, otherToken := seedAccount(t, f, "notebook-scratch-outsider", false)
	viewer, viewToken := seedAccount(t, f, "notebook-scratch-viewer", false)
	for _, membership := range []struct {
		id         string
		capability access.Capability
	}{{owner.ID, access.Edit}, {outsider.ID, access.Edit}, {viewer.ID, access.View}} {
		if err := app.grants.SetGrants(ctx, membership.id, []access.Grant{{Feature: access.Agents, Capability: membership.capability}}); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(home, "Otto", "Scratches", owner.ID)
	path := filepath.Join(root, "saved.ipynb")
	specRoot := filepath.Join(root, "project-jupyter")
	escape := t.TempDir()
	write := func(filename, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	notebook := `{"nbformat":4,"nbformat_minor":5,"metadata":{"kernelspec":{"name":"z-saved","display_name":"Saved Spec","language":"python"}},"cells":[{"id":"saved","cell_type":"code","metadata":{},"source":["print(1)"],"execution_count":2,"outputs":[{"output_type":"stream","name":"stdout","text":["earlier output ☃\n"]}]}]}`
	write(path, notebook)
	for _, name := range []string{"a-first", "z-saved"} {
		write(filepath.Join(specRoot, "kernels", name, "kernel.json"),
			`{"argv":["/argv-is-metadata-only","-f","{connection_file}"],"display_name":"Registered","language":"python","env":{"FIXTURE":"private-spec-environment"}}`)
	}
	write(filepath.Join(escape, "kernels", "outside", "kernel.json"),
		`{"argv":["outside"],"display_name":"Outside","language":"python"}`)
	alias := filepath.Join(root, "linked-outside")
	if err := os.Symlink(escape, alias); err != nil {
		t.Fatal(err)
	}
	vars, err := json.Marshal([]map[string]any{
		{"key": "JUPYTER_PATH", "value": strings.Join([]string{specRoot, alias, specRoot}, string(os.PathListSeparator))},
		{"key": "JUPYTER_PATH", "secret": true, "value": escape},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Writer.ExecContext(ctx, `INSERT INTO ide_project_environments(project_key,root_path,env_vars_json)
		VALUES (?,?,?)`, "local:"+root, root, string(vars)); err != nil {
		t.Fatal(err)
	}
	ws := workspaces.New(store)
	cover, err := ws.Create(ctx, "Covering workspace", home, outsider.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.SetMember(ctx, cover.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	const route = "/api/v1/ide/notebooks/kernels"
	request := func(kind, targetRoot, notebookPath string) string {
		t.Helper()
		encoded, err := json.Marshal(map[string]any{
			"target": map[string]string{"kind": kind, "root": targetRoot}, "notebook_path": notebookPath,
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	initial := request("local", root, path)
	status(t, call(t, app.handler, http.MethodPost, route, initial, "", nil), http.StatusUnauthorized)
	status(t, call(t, app.handler, http.MethodPost, route, initial, otherToken, nil), http.StatusForbidden)
	status(t, call(t, app.handler, http.MethodPost, route, initial, viewToken, nil), http.StatusForbidden)
	status(t, call(t, app.handler, http.MethodPost, route, request("ssh", root, path), token, nil), http.StatusBadRequest)
	status(t, call(t, app.handler, http.MethodGet, route, "", token, nil), http.StatusMethodNotAllowed)

	readPath := "/api/v1/ide/fs/file?" + (url.Values{"kind": {"local"}, "root": {root}, "path": {path}}).Encode()
	status(t, call(t, app.handler, http.MethodGet, readPath, "", otherToken, nil), http.StatusForbidden)
	for range 2 {
		read := call(t, app.handler, http.MethodGet, readPath, "", token, nil)
		status(t, read, http.StatusOK)
		if body := jsonBody(t, read); body["language"] != "notebook" || body["content"] != notebook {
			t.Fatalf("reopen changed the persisted notebook: %s", read.Body)
		}
		list := call(t, app.handler, http.MethodPost, route, initial, token, nil)
		status(t, list, http.StatusOK)
		body := jsonBody(t, list)
		got, ok := body["kernels"].([]any)
		if !ok || len(got) != 2 || !reflect.DeepEqual(body["accelerators"], []any{}) ||
			body["execution_count"] != float64(0) || body["kernel_status"] != nil ||
			body["active_session_id"] != nil || body["active_interpreter"] != nil ||
			strings.Contains(list.Body.String(), "private-spec-environment") {
			t.Fatalf("unexpected notebook metadata response: %s", list.Body)
		}
		for i, name := range []string{"a-first", "z-saved"} {
			spec := got[i].(map[string]any)
			if spec["id"] != "jupyter:"+filepath.Join(specRoot, "kernels", name) ||
				spec["spec_name"] != name || spec["kind"] != "jupyter" || spec["language"] != "python" ||
				spec["origin"] != "workspace" || spec["needs_trust"] != true || spec["active"] != (i == 0) {
				t.Fatalf("wrong registered descriptor %s: %#v", name, spec)
			}
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != notebook {
		t.Fatalf("metadata list changed notebook bytes: %v", err)
	}
	if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
		t.Fatal("notebook metadata list changed the adopted ledger")
	}
}
