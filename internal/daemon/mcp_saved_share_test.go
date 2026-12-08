package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMCPMountedSavedWorkspaceShareEdit(t *testing.T) {
	ctx := context.Background()
	profile := t.TempDir()
	path := filepath.Join(profile, "otto.db")
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
				('owner','owner','fixture','Owner',1,'2025-12-01T00:00:00Z'),
				('manager','manager','fixture','Home manager',0,'2025-12-01T00:00:00Z'),
				('reader','reader','fixture','Shared reader',0,'2025-12-01T00:00:00Z'),
				('denied','denied','fixture','Shared workspace only',0,'2025-12-01T00:00:00Z')`,
			`INSERT INTO workspaces(id,name,root_path,created_at) VALUES
				('home','Home','/fixture/home','2025-12-01T00:00:00Z'),
				('old-share','Old share','/fixture/old','2025-12-01T00:00:00Z'),
				('new-share','New share','/fixture/new','2025-12-01T00:00:00Z')`,
			`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES
				('home','manager','editor'),('old-share','reader','viewer'),('new-share','reader','viewer'),
				('old-share','denied','viewer')`,
			`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES
				('manager','mcp','edit'),('reader','mcp','view'),('denied','mcp','view')`,
			`INSERT INTO settings(key,value_json) VALUES ('mcp_health_interval_secs','0')
				ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`,
			`INSERT INTO mcp_servers(id,workspace_id,name,command,transport,enabled,managed,created_by,created_at,updated_at) VALUES
				('server','home','saved-peer','fixture-only-not-executed','stdio',0,1,'owner','2025-12-01T00:00:00Z','2025-12-01T00:00:00Z'),
				('native','home','native-peer','fixture-only-not-executed','stdio',0,0,'owner','2025-12-01T00:00:00Z','2025-12-01T00:00:00Z')`,
			`INSERT INTO mcp_server_workspaces(server_id,workspace_id) VALUES('server','old-share')`,
			`INSERT INTO mcp_tools(id,server_id,name,description,input_schema_json,annotations_json,risk_label,
				injection_risk,mutating,supports_dry_run,enabled,require_approval,risk_overridden,created_at,updated_at) VALUES
				('visible','server','read_fixture','Fixture read','{}','{}','read','low',0,0,1,0,0,'2025-12-01T00:00:00Z','2025-12-01T00:00:00Z'),
				('hidden','server','hidden_fixture','Fixture hidden','{}','{}','read','low',0,0,1,0,0,'2025-12-01T00:00:00Z','2025-12-01T00:00:00Z')`,
			`UPDATE resource_access_policies SET revision=2 WHERE resource_kind='mcp_server' AND resource_id='server'`,
			`INSERT INTO resource_access_policy_versions(resource_kind,resource_id,revision,policy_json,actor_user_id,created_at)
				VALUES('mcp_server','server',2,'{"kind":"mcp_server","resource_id":"server","mode":"enforced","revision":2,"rules":[
					{"id":"home-configure","subject_kind":"user","subject_id":"manager","effect":"allow","operations":["discover","configure"],"children":null,"grantable_operations":[]},
					{"id":"shared-discover","subject_kind":"user","subject_id":"reader","effect":"allow","operations":["discover"],"children":null,"grantable_operations":[]},
					{"id":"shared-invoke","subject_kind":"user","subject_id":"reader","effect":"allow","operations":["invoke"],"children":["read_fixture"],"grantable_operations":[]}
				]}','owner','2025-12-01T00:00:00Z')`,
		} {
			if _, err := tx.ExecContext(ctx, query); err != nil {
				return err
			}
		}
		return nil
	})
	lock, err := acquireProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	opts := privateFixtureBootOptions(t)
	opts.apiOrigin = "http://127.0.0.1:1" // Captured origin only. Requests go directly through the mounted handler.
	opts.Secrets = secrets.NewFileStore(t.TempDir())
	app, err := newApplication(ctx, store, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	authority := auth.New(store)
	tokens := map[string]string{}
	for _, user := range []string{"owner", "manager", "reader", "denied"} {
		tokens[user], err = authority.Issue(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
	}

	const target = "/api/v1/mcp/servers/server"
	patch := func(user, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := call(t, app.handler, "PATCH", target, body, tokens[user], nil)
		status(t, w, want)
		return w
	}
	library := func(workspace string) []json.RawMessage {
		t.Helper()
		w := call(t, app.handler, "GET", "/api/v1/workspaces/"+workspace+"/mcp/servers", "", tokens["reader"], nil)
		status(t, w, 200)
		var items []json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
			t.Fatal(err)
		}
		return items
	}
	assertScope := func(raw []byte, all bool, shared ...string) {
		t.Helper()
		var row struct {
			ID            string   `json:"id"`
			WorkspaceID   string   `json:"workspace_id"`
			AllWorkspaces *bool    `json:"all_workspaces"`
			Shared        []string `json:"shared_workspace_ids"`
			Enabled       bool     `json:"enabled"`
		}
		if err := json.Unmarshal(raw, &row); err != nil || row.ID != "server" || row.WorkspaceID != "home" ||
			row.AllWorkspaces == nil || *row.AllWorkspaces != all || row.Shared == nil ||
			!slices.Equal(row.Shared, shared) || row.Enabled {
			t.Fatalf("wrong saved scope or server identity: %s (%v)", raw, err)
		}
	}
	ownerDetail := func() json.RawMessage {
		t.Helper()
		w := call(t, app.handler, "GET", target, "", tokens["owner"], nil)
		status(t, w, 200)
		var detail struct{ Server json.RawMessage }
		if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
			t.Fatal(err)
		}
		return detail.Server
	}

	oldLibrary := library("old-share")
	if len(oldLibrary) != 1 || len(library("new-share")) != 0 {
		t.Fatal("preceding shared library rows were not adopted")
	}
	t.Run("shared detail", func(t *testing.T) {
		response := call(t, app.handler, "GET", target, "", tokens["reader"], nil)
		status(t, response, 200)
		var detail struct {
			Server json.RawMessage
			Tools  []struct{ ID, Name string }
		}
		if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil ||
			!bytes.Equal(detail.Server, oldLibrary[0]) ||
			len(detail.Tools) != 1 || detail.Tools[0].ID != "visible" || detail.Tools[0].Name != "read_fixture" {
			t.Fatal("detail did not match the redacted library and authorized saved tool", err, response.Body.String())
		}
		if strings.Contains(response.Body.String(), "fixture-only-not-executed") {
			t.Fatal("shared detail disclosed home configuration")
		}
		status(t, call(t, app.handler, "GET", target, "", tokens["denied"], nil), 404)
	})
	edit := patch("owner", `{"all_workspaces":false,"shared_workspace_ids":["new-share","home","new-share"]}`, 200)
	assertScope(edit.Body.Bytes(), false, "new-share")
	assertScope(ownerDetail(), false, "new-share")
	if len(library("old-share")) != 0 {
		t.Fatal("the previous share still advertises after replacement")
	}
	redacted := library("new-share")
	if len(redacted) != 1 || strings.Contains(string(redacted[0]), "fixture-only-not-executed") {
		t.Fatalf("new share missing or configuration disclosed: %s", redacted)
	}
	assertScope(redacted[0], false)

	// The manager has home configure but lacks authority to widen availability.
	patch("manager", `{"description":"manager can configure"}`, 200)
	patch("reader", `{"all_workspaces":true}`, 403)
	w := patch("manager", `{"all_workspaces":true}`, 403)
	if !strings.Contains(w.Body.String(), "only the owner can change where an MCP server is available") {
		t.Fatal(w.Body.String())
	}
	patch("owner", `{"enabled":true,"shared_workspace_ids":["missing"]}`, 400)
	patch("owner", `{"shared_workspace_ids":["scratch"]}`, 400)
	patch("owner", `{"name":"native-peer","all_workspaces":true}`, 409)
	assertScope(ownerDetail(), false, "new-share")
	w = call(t, app.handler, "PATCH", "/api/v1/mcp/servers/native", `{"shared_workspace_ids":["new-share"]}`, tokens["owner"], nil)
	status(t, w, 400)
	if !strings.Contains(w.Body.String(), "run it through Otto first to share it") {
		t.Fatal(w.Body.String())
	}

	all := patch("owner", `{"all_workspaces":true}`, 200)
	assertScope(all.Body.Bytes(), true)
	home := patch("owner", `{"all_workspaces":false}`, 200)
	assertScope(home.Body.Bytes(), false)
	if len(library("old-share")) != 0 || len(library("new-share")) != 0 {
		t.Fatal("old links reappeared when narrowing to home")
	}
	status(t, call(t, app.handler, "GET", target, "", tokens["reader"], nil), 403)
	if after := mcpReleaseLedgerWitness(t, store.Reader); after != ledger {
		t.Fatal("share edit changed the preceding SQLx ledger")
	}
}
