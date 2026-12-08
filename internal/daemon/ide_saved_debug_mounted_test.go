package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedIDESavedDebugSettings(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	root := filepath.Join(home, "fixture-project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "fixture-alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	attached := t.TempDir()
	attached, err = filepath.EvalSymlinks(attached)
	if err != nil {
		t.Fatal(err)
	}
	unshared := t.TempDir()
	attachedAlias := filepath.Join(home, "attached-alias")
	if err := os.Symlink(attached, attachedAlias); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(root, "main.go")
	if err := os.WriteFile(entry, []byte("package main\n\nfunc main() {\n\tprintln(42)\n}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	sdk := filepath.Join(root, "fixture-sdk", "bin", "go")
	path := filepath.Join(t.TempDir(), "adopted.db")
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		moduleSettings, err := json.Marshal(map[string]string{
			root + "/module/": "  /fixture/sdk  ", "empty": "  ",
		})
		if err != nil {
			return err
		}
		moduleTags, err := json.Marshal(map[string][]string{root + "/module/": {}})
		if err != nil {
			return err
		}
		vars, err := json.Marshal([]map[string]any{
			{"key": "EXAMPLE", "value": "one"},
			{"key": "TOKEN", "secret": true, "secret_ref": "fixture-secret-ref", "value": "fixture-secret-plaintext"},
			{"key": "__otto_module_sdks__", "value": string(moduleSettings)},
			{"key": "__otto_go_build_tags__", "value": `["custom, second", "custom"]`},
			{"key": "__otto_module_go_build_tags__", "value": string(moduleTags)},
			{"key": "__otto_module_sdks__", "secret": true, "value": `{"module":"fixture-secret-plaintext"}`},
		})
		if err != nil {
			return err
		}
		roots, err := json.Marshal([]string{attachedAlias, unshared, root, attached})
		if err != nil {
			return err
		}
		_, err = tx.Exec(`
			INSERT INTO ide_project_environments(project_key,root_path,go_root,inherit_shell_env,env_vars_json,additional_roots_json)
			VALUES(?,?,?,0,?,?);
			INSERT INTO ide_run_configs(id,project_key,root_path,name,runner,args_json,cwd,target_path,
				build_flags_json,env_overrides_json,env_file,inherit_shell_env,sdk_path,toolchain_id)
			VALUES('fixture-saved',?,?,'Saved Debug','go_run','["run","."]',?,?,
				'["-tags=fixture"]','{"FIXTURE":"one","__otto_coverage__":"1","__otto_hidden":"private-marker"}',
				'.env.fixture',0,?,'saved-toolchain');
			INSERT INTO ide_run_configs(id,project_key,root_path,name) VALUES('other','local:/unrelated','/unrelated','Other');
		`, "local:"+root, root, filepath.Dir(sdk),
			string(vars), string(roots),
			"local:"+root, root, root, entry, sdk)
		return err
	})
	options := privateFixtureBootOptions(t)
	options.Home = func() (string, bool) { return home, true }
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	options.apiOrigin = "http://" + listener.Addr().String()
	fixture := func(t *testing.T) *bootFixture {
		t.Helper()
		store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		app, err := newApplication(ctx, store, options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Close)
		return &bootFixture{app, store, options}
	}
	query := url.Values{"kind": {"local"}, "root": {alias}, "mode": {"fast"}}
	route := "/api/v1/ide/environments?"
	var viewer, outsider string
	if !t.Run("select-private-workspace", func(t *testing.T) {
		f := fixture(t)
		owner, _ := seedAccount(t, f, "saved-debug-owner", true)
		person, token := seedAccount(t, f, "saved-debug-viewer", false)
		viewer = token
		_, outsider = seedAccount(t, f, "saved-debug-outsider", false)
		ws := workspaces.New(f.store)
		project, err := ws.Create(ctx, "Debug root", root, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.SetMember(ctx, project.ID, person.ID, workspaces.Viewer); err != nil {
			t.Fatal(err)
		}
		sibling, err := ws.Create(ctx, "Attached root", attached, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.SetMember(ctx, sibling.ID, person.ID, workspaces.Viewer); err != nil {
			t.Fatal(err)
		}
		query.Set("workspace_id", project.ID)
		status(t, call(t, f.app.handler, http.MethodGet, route+query.Encode(), "", "", nil), http.StatusUnauthorized)
		status(t, call(t, f.app.handler, http.MethodGet, route+query.Encode(), "", outsider, nil), http.StatusForbidden)
		status(t, call(t, f.app.handler, http.MethodGet, route+query.Encode(), "", viewer, nil), http.StatusOK)
	}) {
		return
	}
	t.Run("reopen-same-profile", func(t *testing.T) {
		f := fixture(t)
		for _, mode := range []string{"fast", ""} {
			query.Set("mode", mode)
			res := call(t, f.app.handler, http.MethodGet, route+query.Encode(), "", viewer, nil)
			status(t, res, http.StatusOK)
			body := jsonBody(t, res)
			rows, ok := body["configs"].([]any)
			if !ok || len(rows) != 1 {
				t.Fatalf("expected exactly one saved config: %s", res.Body)
			}
			row, ok := rows[0].(map[string]any)
			want := map[string]any{
				"id": "fixture-saved", "name": "Saved Debug", "runner": "go_run", "cwd": root, "target_path": entry,
				"args": []any{"run", "."}, "build_flags": []any{"-tags=fixture"}, "env_file": ".env.fixture",
				"env_overrides": map[string]any{"FIXTURE": "one"}, "inherit_shell_env": false,
				"sdk_path": sdk, "toolchain_id": "saved-toolchain", "coverage": true, "auto_detected": false,
			}
			for key, value := range want {
				if !ok || !reflect.DeepEqual(row[key], value) {
					t.Fatalf("%s = %#v, want %#v", key, row[key], value)
				}
			}
			env, ok := body["env"].(map[string]any)
			if !ok || env["inherit_shell_env"] != false || env["go_root"] != filepath.Dir(sdk) ||
				!reflect.DeepEqual(env["additional_roots"], []any{attached}) ||
				!reflect.DeepEqual(env["module_sdks"], map[string]any{root + "/module": "/fixture/sdk"}) ||
				!reflect.DeepEqual(env["go_build_tags"], []any{"custom", "second"}) ||
				!reflect.DeepEqual(env["module_go_build_tags"], map[string]any{root + "/module": []any{}}) ||
				!reflect.DeepEqual(env["env_vars"], []any{
					map[string]any{"key": "EXAMPLE", "value": "one", "secret": false, "has_secret": false},
					map[string]any{"key": "TOKEN", "secret": true, "has_secret": true},
				}) || strings.Contains(res.Body.String(), "fixture-secret") || strings.Contains(res.Body.String(), "private-marker") || strings.Contains(res.Body.String(), "__otto_") {
				t.Fatalf("project environment projection changed: %s", res.Body)
			}
		}
		if got := mcpReleaseLedgerWitness(t, f.store.Reader); got != ledger {
			t.Fatal("reopened settings modified the signed ledger")
		}
		// Workspace read access does not authorize a local shell preference change.
		status(t, call(t, f.app.handler, http.MethodPut, route+query.Encode(), `{}`, viewer, nil), http.StatusForbidden)
	})
}

func TestMountedIDESavedDebugSettingsFreshGo(t *testing.T) {
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "fresh-debug-settings", true)
	trusted := url.Values{"kind": {"local"}, "root": {t.TempDir()}, "mode": {"fast"}}
	res := call(t, f.app.handler, http.MethodGet, "/api/v1/ide/environments?"+trusted.Encode(), "", token, nil)
	status(t, res, http.StatusOK)
	var body struct {
		Configs []json.RawMessage
		Env     struct {
			InheritShellEnv bool `json:"inherit_shell_env"`
		}
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || !body.Env.InheritShellEnv ||
		body.Configs == nil || len(body.Configs) != 0 {
		t.Fatalf("fresh settings = %s (%v)", res.Body, err)
	}
}
