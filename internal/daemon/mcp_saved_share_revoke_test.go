package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/mcp"
	"otto/internal/secrets"
	"otto/internal/state"
)

// The adopted server stays disabled. These management reads serve its saved
// metadata without contacting a provider or starting a catalog worker.
func TestMCPMountedAdoptedShareRevokesOpenToolMetadata(t *testing.T) {
	ctx := context.Background()
	profile := t.TempDir()
	path := filepath.Join(profile, "otto.db")
	const (
		savedServer   = "/api/v1/mcp/servers/server"
		savedTools    = savedServer + "/tools"
		targetLibrary = "/api/v1/workspaces/shared/mcp/servers"
		capabilities  = "/api/v1/access/mcp_server/capabilities/batch"
		configMarker  = "/fixture/mcp-never-executed"
		toolNote      = "Synthetic persisted read metadata"
	)
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
				('owner','owner','fixture','Owner',1,'2025-12-01T00:00:00Z'),
				('reader','reader','fixture','Shared reader',0,'2025-12-01T00:00:00Z')`,
			`INSERT INTO workspaces(id,name,root_path,created_at) VALUES
				('home','Home','/fixture/home','2025-12-01T00:00:00Z'),
				('shared','Shared','/fixture/shared','2025-12-01T00:00:00Z')`,
			`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('shared','reader','viewer')`,
			`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('reader','mcp','view')`,
			`INSERT INTO settings(key,value_json) VALUES('mcp_health_interval_secs','0')
				ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`,
			`INSERT INTO mcp_servers(id,workspace_id,name,command,transport,enabled,managed,tools_count,created_by,created_at,updated_at)
				VALUES('server','home','saved-peer','` + configMarker + `','stdio',0,1,1,'owner','2025-12-01T00:00:00Z','2025-12-01T00:00:00Z')`,
			`INSERT INTO mcp_server_workspaces(server_id,workspace_id) VALUES('server','shared')`,
			`INSERT INTO mcp_tools(id,server_id,name,description,input_schema_json,annotations_json,risk_label,
				injection_risk,enabled,created_at,updated_at)
				VALUES('tool','server','read_fixture','` + toolNote + `','{"type":"object"}','{}','read','low',1,
					'2025-12-01T00:00:00Z','2025-12-01T00:00:00Z')`,
			`UPDATE resource_access_policies SET revision=2 WHERE resource_kind='mcp_server' AND resource_id='server'`,
			`INSERT INTO resource_access_policy_versions(resource_kind,resource_id,revision,policy_json,actor_user_id,created_at)
				VALUES('mcp_server','server',2,'{"kind":"mcp_server","resource_id":"server","mode":"enforced","revision":2,"rules":[
					{"id":"discover","subject_kind":"user","subject_id":"reader","effect":"allow","operations":["discover"],"children":null,"grantable_operations":[]},
					{"id":"read","subject_kind":"user","subject_id":"reader","effect":"allow","operations":["invoke"],"children":["read_fixture"],"grantable_operations":[]}
				]}','owner','2025-12-01T00:00:00Z')`,
		} {
			if _, err := tx.ExecContext(ctx, query); err != nil {
				return err
			}
		}
		return nil
	})
	opts := privateFixtureBootOptions(t)
	opts.apiOrigin = "http://127.0.0.1:1" // Fixture origin only; requests go directly to the handler.
	opts.Secrets = secrets.NewFileStore(t.TempDir())
	withMounted := func(check func(*application, *state.Store)) {
		t.Helper()
		lock, err := acquireProfile(profile)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = lock.Close() }()
		store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		}()
		app, err := newApplication(ctx, store, opts)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			app.Close()
			if err := app.closeState.diagnostic(); err != nil {
				t.Error(err)
			}
		}()
		check(app, store)
	}
	assertSavedTool := func(raw []byte) {
		t.Helper()
		var tools []mcp.Tool
		if err := json.Unmarshal(raw, &tools); err != nil || len(tools) != 1 || tools[0].ServerID != "server" ||
			tools[0].ID != "tool" || tools[0].Name != "read_fixture" || tools[0].Description == nil ||
			*tools[0].Description != toolNote || !tools[0].Enabled {
			t.Fatal("saved metadata identity or description changed", err)
		}
	}
	assertDenied := func(app *application, store *state.Store, owner, reader string) {
		t.Helper()
		list := call(t, app.handler, "GET", targetLibrary, "", reader, nil)
		status(t, list, 200)
		if strings.TrimSpace(list.Body.String()) != "[]" {
			t.Fatal("retired share remains in the target Library")
		}
		for _, route := range []string{savedServer, savedTools} {
			denied := call(t, app.handler, "GET", route, "", reader, nil)
			status(t, denied, 403)
			if strings.Contains(denied.Body.String(), toolNote) || strings.Contains(denied.Body.String(), configMarker) {
				t.Fatal("ordinary denied reopen retained saved metadata")
			}
		}
		caps := call(t, app.handler, "POST", capabilities, `{"ids":["server"]}`, reader, nil)
		status(t, caps, 200)
		if strings.TrimSpace(caps.Body.String()) != "[null]" {
			t.Fatal("capability refresh did not retire the cached discover decision")
		}
		raw := call(t, app.handler, "GET", savedServer, "", owner, nil)
		status(t, raw, 200)
		var detail struct {
			Server mcp.ServerDetail `json:"server"`
			Tools  json.RawMessage  `json:"tools"`
		}
		if err := json.Unmarshal(raw.Body.Bytes(), &detail); err != nil || detail.Server.ID != "server" ||
			detail.Server.WorkspaceID != "home" || detail.Server.Enabled || detail.Server.AllWorkspaces ||
			len(detail.Server.SharedWorkspaceIDs) != 0 || detail.Server.Command != configMarker {
			t.Fatal("owner lost saved configuration or retired link returned", err)
		}
		assertSavedTool(detail.Tools)
		if app.mcp == nil || app.mcp.service.PooledClients() != 0 {
			t.Fatal("saved metadata reads acquired a provider client")
		}
		var savedLinks, memberships, logged int
		if err := store.Reader.QueryRowContext(ctx, `SELECT
			(SELECT COUNT(*) FROM mcp_server_workspaces WHERE server_id='server'),
			(SELECT COUNT(*) FROM workspace_members WHERE workspace_id='shared' AND user_id='reader' AND role='viewer'),
			(SELECT COUNT(*) FROM mcp_call_log)`).Scan(&savedLinks, &memberships, &logged); err != nil ||
			savedLinks != 0 || memberships != 1 || logged != 0 || mcpReleaseLedgerWitness(t, store.Reader) != ledger {
			t.Fatal("scope removal changed membership, executed work or altered signed predecessor ledger", err)
		}
	}
	var owner, reader string
	var notices []events.ResourceAccessChanged
	withMounted(func(app *application, store *state.Store) {
		var err error
		authority := auth.New(store)
		owner, err = authority.Issue(ctx, "owner")
		if err != nil {
			t.Fatal(err)
		}
		reader, err = authority.Issue(ctx, "reader")
		if err != nil {
			t.Fatal(err)
		}
		warm := call(t, app.handler, "GET", savedTools, "", reader, nil)
		status(t, warm, 200)
		assertSavedTool(warm.Body.Bytes())
		warmDetail := call(t, app.handler, "GET", savedServer, "", reader, nil)
		status(t, warmDetail, 200)
		if strings.Contains(warmDetail.Body.String(), configMarker) {
			t.Fatal("warm shared detail disclosed the home command")
		}
		caps := call(t, app.handler, "POST", capabilities, `{"ids":["server"]}`, reader, nil)
		status(t, caps, 200)
		var initial []struct {
			Operations map[string]struct{ Allowed bool } `json:"operations"`
		}
		if err := json.Unmarshal(caps.Body.Bytes(), &initial); err != nil || len(initial) != 1 ||
			!initial[0].Operations["discover"].Allowed || initial[0].Operations["configure"].Allowed {
			t.Fatal("viewer has no cached discover-only capability to retire", err)
		}

		sub := app.eventBus.Subscribe()
		defer sub.Close()
		collect := func() []events.ResourceAccessChanged {
			t.Helper()
			var found []events.ResourceAccessChanged
			for {
				event, err := sub.TryRecv()
				if errors.Is(err, events.ErrEmpty) {
					return found
				}
				if err != nil {
					t.Fatal(err)
				}
				if change, ok := event.(events.ResourceAccessChanged); ok {
					found = append(found, change)
				}
			}
		}
		status(t, call(t, app.handler, "PATCH", savedServer,
			`{"all_workspaces":false,"shared_workspace_ids":["shared"]}`, owner, nil), 200)
		if len(collect()) != 0 {
			t.Error("identical workspace scope emitted a revocation notice")
		}
		status(t, call(t, app.handler, "PATCH", savedServer,
			`{"all_workspaces":false,"shared_workspace_ids":[]}`, owner, nil), 200)
		notices = collect()
		assertDenied(app, store, owner, reader)
	})
	withMounted(func(app *application, store *state.Store) { assertDenied(app, store, owner, reader) })
	if len(notices) != 1 || notices[0].Kind == nil || *notices[0].Kind != "mcp_server" || notices[0].ResourceID != nil {
		t.Fatal("committed scope removal did not emit exactly one identifier-free MCP capability refresh")
	}
}
