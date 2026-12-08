package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"otto/internal/state"
)

func TestMountedIDESavedDebugConfigurationSave(t *testing.T) {
	ctx := context.Background()
	home, root, foreignRoot := t.TempDir(), t.TempDir(), t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	foreignRoot, err = filepath.EvalSymlinks(foreignRoot)
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "fixture.db")
	ledger := seedMCPReleaseProfile(t, dbPath, func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			INSERT INTO ide_run_configs(id,project_key,root_path,name,runner,env_overrides_json,compound_ids_json,toolchain_id,created_at)
			VALUES('saved',?,?,'Old','go_run','{"__otto_coverage__":"1"}','["child-1"]','old-tool','old'),
			       ('foreign',?,?,'Foreign','go_run','{}','[]',NULL,'foreign-created')`,
			"local:"+root, root, "local:"+foreignRoot, foreignRoot)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO ide_run_configs(id,project_key,root_path,target_kind,connection_id,name)
			VALUES('remote',?,?,'ssh','fixture-connection','Preserve remote')`, "local:"+root, root)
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
	open := func(t *testing.T) *bootFixture {
		t.Helper()
		store, err := state.OpenExistingProfile(ctx, dbPath, state.ExistingRelease0710)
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
	post := func(t *testing.T, f *bootFixture, token, id, name string) map[string]any {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"target": map[string]string{"kind": "local", "root": root}, "id": id,
			"name": name, "runner": "go", "args": []string{"run", "."}, "inherit_shell_env": false,
			"sdk_path": filepath.Join(root, "fixture-go"), "target_path": filepath.Join(root, "main.go"),
			"env_overrides": map[string]string{"FIXTURE": "yes"},
		})
		if err != nil {
			t.Fatal(err)
		}
		res := call(t, f.app.handler, http.MethodPost, "/api/v1/ide/run-configs", string(body), token, nil)
		if token == "" {
			status(t, res, http.StatusUnauthorized)
			return nil
		}
		return map[string]any{"code": res.Code, "body": jsonBody(t, res)}
	}
	var token, createdID string
	if !t.Run("save", func(t *testing.T) {
		f := open(t)
		_, token = seedAccount(t, f, "debug-config-owner", true)
		_, viewer := seedAccount(t, f, "debug-config-viewer", false)
		post(t, f, "", "saved", "No auth")
		if response := post(t, f, token, "remote", "Must not become local"); response["code"] != http.StatusForbidden {
			t.Fatalf("remote row overwrite was not refused: %v", response)
		}
		if got := post(t, f, viewer, "saved", "No root"); got["code"] != http.StatusForbidden {
			t.Fatalf("non-root save = %v", got)
		}
		got := post(t, f, token, "saved", "Renamed")
		if got["code"] != http.StatusOK {
			t.Fatalf("ordinary save = %v", got)
		}
		cfg := got["body"].(map[string]any)["config"].(map[string]any)
		if cfg["name"] != "Renamed" || cfg["runner"] != "go_run" || cfg["coverage"] != true ||
			cfg["toolchain_id"] != "old-tool" || !reflect.DeepEqual(cfg["compound_configs"], []any{"child-1"}) {
			t.Fatalf("legacy optional fields changed: %v", cfg)
		}
		if got := post(t, f, token, "foreign", "Cross-project edit"); got["code"] != http.StatusForbidden {
			t.Fatalf("cross-project save = %v", got)
		}
		got = post(t, f, token, "auto:detected", "New configuration")
		if got["code"] != http.StatusOK {
			t.Fatalf("ordinary create = %v", got)
		}
		createdID, _ = got["body"].(map[string]any)["config"].(map[string]any)["id"].(string)
		if !strings.HasPrefix(createdID, "rc_") {
			t.Fatalf("created config ID = %q", createdID)
		}
	}) {
		return
	}
	t.Run("reopen", func(t *testing.T) {
		f := open(t)
		q := url.Values{"kind": {"local"}, "root": {root}, "mode": {"fast"}}
		res := call(t, f.app.handler, http.MethodGet, "/api/v1/ide/environments?"+q.Encode(), "", token, nil)
		status(t, res, http.StatusOK)
		configs, ok := jsonBody(t, res)["configs"].([]any)
		if !ok || len(configs) != 2 {
			t.Fatalf("expected two saved configurations: %s", res.Body)
		}
		seen := make(map[string]map[string]any)
		for _, raw := range configs {
			cfg := raw.(map[string]any)
			seen[cfg["id"].(string)] = cfg
		}
		if seen["saved"]["name"] != "Renamed" || seen["saved"]["inherit_shell_env"] != false ||
			seen["saved"]["sdk_path"] != filepath.Join(root, "fixture-go") || seen[createdID]["name"] != "New configuration" {
			t.Fatalf("reopened settings: %s", res.Body)
		}
		var foreignName, created string
		if err := f.store.Reader.QueryRowContext(ctx, "SELECT name,created_at FROM ide_run_configs WHERE id='foreign'").Scan(&foreignName, &created); err != nil ||
			foreignName != "Foreign" || created != "foreign-created" {
			t.Fatalf("foreign row changed: %q %q (%v)", foreignName, created, err)
		}
		_, nonRoot := seedAccount(t, f, "debug-config-delete-non-root", false)
		deleteURL := func(id, root string) string {
			q := url.Values{"kind": {"local"}, "root": {root}}
			return "/api/v1/ide/run-configs/" + url.PathEscape(id) + "?" + q.Encode()
		}
		status(t, call(t, f.app.handler, http.MethodDelete, deleteURL("saved", root), "", nonRoot, nil), http.StatusForbidden)
		status(t, call(t, f.app.handler, http.MethodDelete, deleteURL("foreign", root), "", token, nil), http.StatusNotFound)
		removed := call(t, f.app.handler, http.MethodDelete, deleteURL("saved", root), "", token, nil)
		status(t, removed, http.StatusOK)
		if jsonBody(t, removed)["ok"] != true {
			t.Fatal("delete did not report success")
		}
		status(t, call(t, f.app.handler, http.MethodDelete, deleteURL("saved", root), "", token, nil), http.StatusNotFound)
		res = call(t, f.app.handler, http.MethodGet, "/api/v1/ide/environments?"+q.Encode(), "", token, nil)
		status(t, res, http.StatusOK)
		configs, ok = jsonBody(t, res)["configs"].([]any)
		if !ok || len(configs) != 1 || configs[0].(map[string]any)["id"] != createdID {
			t.Fatalf("only the created project config should remain: %s", res.Body)
		}
		if err := f.store.Reader.QueryRowContext(ctx, "SELECT name FROM ide_run_configs WHERE id='foreign'").Scan(&foreignName); err != nil ||
			foreignName != "Foreign" {
			t.Fatalf("foreign row changed after denied delete: %q (%v)", foreignName, err)
		}
		if got := mcpReleaseLedgerWitness(t, f.store.Reader); got != ledger {
			t.Fatal("run configuration save altered the signed ledger")
		}
	})
}

func TestMountedIDESavedDebugConfigurationSaveFresh(t *testing.T) {
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "fresh-debug-config-owner", true)
	root := t.TempDir()
	body, err := json.Marshal(map[string]any{
		"target": map[string]string{"kind": "local", "root": root},
		"name":   "Fresh saved Debug", "runner": "go_run", "inherit_shell_env": false,
		"args": []string{"run", "."}, "target_path": filepath.Join(root, "main.go"),
	})
	if err != nil {
		t.Fatal(err)
	}
	res := call(t, f.app.handler, http.MethodPost, "/api/v1/ide/run-configs", string(body), token, nil)
	status(t, res, http.StatusOK)
	cfg := jsonBody(t, res)["config"].(map[string]any)
	id := cfg["id"].(string)
	query := url.Values{"kind": {"local"}, "root": {root}, "mode": {"fast"}}.Encode()
	read := call(t, f.app.handler, http.MethodGet, "/api/v1/ide/environments?"+query, "", token, nil)
	status(t, read, http.StatusOK)
	rows := jsonBody(t, read)["configs"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["id"] != id ||
		rows[0].(map[string]any)["inherit_shell_env"] != false {
		t.Fatalf("fresh stored configuration changed on read: %v", rows)
	}
	status(t, call(t, f.app.handler, http.MethodDelete, "/api/v1/ide/run-configs/"+url.PathEscape(id)+"?"+query, "", token, nil), http.StatusOK)
}
