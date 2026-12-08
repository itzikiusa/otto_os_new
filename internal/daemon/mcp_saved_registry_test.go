package daemon

import (
	"context"
	"crypto/sha512"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/mcp"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMCPMountedSavedRegistryScopeAndDefault(t *testing.T) {
	testMCPMountedSavedRegistryScopeAndDefault(t, "http")
}

func testMCPMountedSavedRegistryScopeAndDefault(t *testing.T, transport string) {
	t.Helper()
	const serverID = "saved-server"
	const toolID = "saved-tool"
	const profileID = "saved-default-profile"
	const header = "X-Saved-Fixture"
	const headerValue = "synthetic-preceding-value"
	toolSpec := map[string]any{
		"name": "read_fixture", "description": "Read a fixture",
		"inputSchema": map[string]any{"type": "object"},
		"annotations": map[string]any{"readOnlyHint": true},
	}
	var received, discoveries, calls atomic.Int32
	rpc := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		if r.Header.Get(header) != headerValue {
			t.Error("provider did not receive the synthetic saved header")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error("invalid provider request", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]string{"name": "saved-fixture", "version": "1"},
			}
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			discoveries.Add(1)
			result = map[string]any{"tools": []any{toolSpec}}
		case "tools/call":
			calls.Add(1)
			if request.Params.Name != "read_fixture" {
				t.Error("stable tool identity was lost")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			result = map[string]any{"content": []map[string]string{{"type": "text", "text": "saved fixture result"}}}
		default:
			t.Error("unexpected provider method", request.Method)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}); err != nil {
			t.Error(err)
		}
	})
	var peer *httptest.Server
	if transport == "sse" {
		peer = newAdoptedMCPEventPeer(t, rpc, header, headerValue, &received)
	} else {
		peer = httptest.NewServer(rpc)
	}
	t.Cleanup(peer.Close)

	ctx := context.Background()
	const owner = "saved-owner"
	const member = "saved-member"
	const home = "saved-home"
	const shared = "saved-shared"
	const unrelated = "saved-unrelated"
	const stamp = "2025-12-01T00:00:00Z"
	profile := t.TempDir()
	blob := `{"env":{},"headers":{"X-Saved-Fixture":"synthetic-preceding-value"}}`
	var credentialStore secrets.SecretStore
	verifyCredentials := func() {}
	if transport == "sse" {
		credentialStore, verifyCredentials = adoptedMCPEncryptedHeader(t, profile, "mcp-"+serverID, blob)
	} else {
		fileSecrets := secrets.NewFileStore(t.TempDir())
		if err := fileSecrets.Put("mcp-"+serverID, blob); err != nil {
			t.Fatal(err)
		}
		credentialStore = fileSecrets
	}
	path := filepath.Join(profile, "otto.db")
	ledgerBefore := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		exec := func(query string, args ...any) error {
			_, err := tx.ExecContext(ctx, query, args...)
			return err
		}
		if err := exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)
			VALUES (?,?,'synthetic-disabled-password','Fixture Owner',1,?),
			       (?,?,'synthetic-disabled-password','Fixture Member',0,?)`,
			owner, owner, stamp, member, member, stamp); err != nil {
			return err
		}
		for _, wid := range []string{home, shared, unrelated} {
			if err := exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES(?,?,?,?)`,
				wid, wid, t.TempDir(), stamp); err != nil {
				return err
			}
			if wid == home {
				continue
			}
			if err := exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,'editor')`, wid, member); err != nil {
				return err
			}
		}
		if err := exec(`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES(?,'mcp','edit')`, member); err != nil {
			return err
		}
		if err := exec(`INSERT INTO settings(key,value_json) VALUES
			('mcp_health_interval_secs','0'),('mcp_otto_server_enabled','true'),
			('mcp_otto_server_tools','["list_workspaces","k8s_logs"]')
			ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`); err != nil {
			return err
		}
		if err := exec(`INSERT INTO mcp_servers
			(id,workspace_id,name,command,transport,url,enabled,managed,default_tool_access,
			injection_risk,secret_ref,secret_header_keys,tools_count,created_by,created_at,updated_at)
			VALUES(?,?,'saved-peer','',?,?,1,1,'allow','low',?, '["X-Saved-Fixture"]',1,?,?,?)`,
			serverID, home, transport, peer.URL, "mcp-"+serverID, owner, stamp, stamp); err != nil {
			return err
		}
		if err := exec(`INSERT INTO mcp_server_workspaces(server_id,workspace_id) VALUES(?,?)`, serverID, shared); err != nil {
			return err
		}
		if err := exec(`INSERT INTO mcp_servers
			(id,workspace_id,name,command,transport,url,enabled,managed,all_workspaces,created_by,created_at,updated_at)
			VALUES('saved-disabled',?,'saved-disabled','','http',?,0,1,1,?,?,?)`,
			home, peer.URL, owner, stamp, stamp); err != nil {
			return err
		}
		// Raw server inserts create empty enforced policies. Save only the
		// member grants needed by the preceding shared and all-workspace rows.
		for _, grant := range []struct {
			serverID   string
			operations []string
		}{
			{serverID, []string{"discover", "invoke"}},
			{"saved-disabled", []string{"discover"}},
		} {
			policy := access.AccessPolicy{
				Kind: access.MCPServer, ResourceID: grant.serverID, Mode: access.Enforced, Revision: 2,
				Rules: []access.AccessRule{{
					ID: "saved-member-" + grant.serverID, SubjectKind: access.SubjectUser, SubjectID: member,
					Effect: access.Allow, Operations: grant.operations, GrantableOperations: []string{},
				}},
			}
			raw, err := json.Marshal(policy)
			if err != nil {
				return err
			}
			if err := exec(`UPDATE resource_access_policies SET revision=2, updated_at=?
				WHERE resource_kind='mcp_server' AND resource_id=? AND revision=1`, stamp, grant.serverID); err != nil {
				return err
			}
			if err := exec(`INSERT INTO resource_access_policy_versions
				(resource_kind,resource_id,revision,policy_json,actor_user_id,created_at)
				VALUES('mcp_server',?,2,?,?,?)`, grant.serverID, string(raw), owner, stamp); err != nil {
				return err
			}
		}
		if err := exec(`INSERT INTO mcp_tools(id,server_id,name,description,input_schema_json,annotations_json,risk_label,
			injection_risk,mutating,supports_dry_run,enabled,require_approval,risk_overridden,created_at,updated_at)
			VALUES(?,?,'read_fixture','Read a fixture','{"type":"object"}','{"readOnlyHint":true}',
			'read','low',0,0,1,0,0,?,?)`, toolID, serverID, stamp, stamp); err != nil {
			return err
		}
		if err := exec(`UPDATE mcp_profiles SET is_default=0 WHERE is_default=1`); err != nil {
			return err
		}
		return exec(`INSERT INTO mcp_profiles(id,name,description,all_tools,groups_json,include_tools_json,exclude_tools_json,
			builtin,locked,is_default,created_by,created_at,updated_at)
			VALUES(?,'Saved default','',0,'[]','["list_workspaces"]','[]',0,0,1,?,?,?)`,
			profileID, owner, stamp, stamp)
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
	opts := privateFixtureFacts(t)
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	opts.apiOrigin = "http://" + listener.Addr().String()
	opts.Secrets = credentialStore
	opts.Kubernetes = privateKubernetesAdapters(t, opts.Home)
	opts.Usage = privateUsageAdapters(opts.Home)
	app, err := newApplication(ctx, store, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	authority := auth.New(store)
	rootToken, err := authority.Issue(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	memberToken, err := authority.Issue(ctx, member)
	if err != nil {
		t.Fatal(err)
	}

	client := app.handler
	library := call(t, client, "GET", "/api/v1/workspaces/"+shared+"/mcp/servers", "", memberToken, nil)
	status(t, library, 200)
	var servers []mcp.ServerDetail
	if err := json.Unmarshal(library.Body.Bytes(), &servers); err != nil || len(servers) != 2 {
		t.Fatal("saved scope rows missing", err, library.Body.String())
	}
	if servers[0].ID != "saved-disabled" || servers[0].Enabled || servers[1].ID != serverID ||
		servers[1].WorkspaceID != home || servers[1].Transport != transport || servers[1].URL != nil || servers[1].HasSecret ||
		len(servers[1].SecretHeaderKeys) != 0 || servers[1].ToolsCount != 1 {
		t.Fatal("saved scope, home, disabled state or config redaction changed")
	}

	profiles := call(t, client, "GET", "/api/v1/mcp/profiles", "", rootToken, nil)
	status(t, profiles, 200)
	if jsonBody(t, profiles)["default_id"] != profileID {
		t.Fatal("saved default profile was replaced")
	}
	outward := call(t, client, "POST", "/api/v1/mcp/http?profile=default",
		`{"jsonrpc":"2.0","id":"stored","method":"tools/list","params":{}}`, rootToken, nil)
	status(t, outward, 200)
	var outwardList struct {
		Result struct {
			Tools []struct{ Name string } `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(outward.Body.Bytes(), &outwardList); err != nil ||
		len(outwardList.Result.Tools) != 1 || outwardList.Result.Tools[0].Name != "otto.list_workspaces" {
		t.Fatal("mounted outward list did not use the saved default", err, outward.Body.String())
	}

	providerPath := "/api/v1/mcp/servers/" + serverID
	if transport == "sse" {
		status(t, call(t, client, "POST", providerPath+"/discover", "", memberToken, nil), 403)
		detail := call(t, client, "GET", providerPath, "", rootToken, nil)
		status(t, detail, 200)
		var saved struct {
			Server mcp.ServerDetail `json:"server"`
		}
		if err := json.Unmarshal(detail.Body.Bytes(), &saved); err != nil ||
			saved.Server.ID != serverID || saved.Server.Transport != transport ||
			saved.Server.URL == nil || *saved.Server.URL != peer.URL || !saved.Server.HasSecret ||
			strings.Contains(detail.Body.String(), headerValue) || received.Load() != 0 {
			t.Fatal("adopted SSE settings changed or a pre-discovery read or denial dispatched")
		}
	}
	discovered := call(t, client, "POST", providerPath+"/discover", "", rootToken, nil)
	status(t, discovered, 200)
	var tools []mcp.Tool
	if err := json.Unmarshal(discovered.Body.Bytes(), &tools); err != nil || len(tools) != 1 ||
		tools[0].ID != toolID || tools[0].ServerID != serverID || tools[0].Name != "read_fixture" ||
		discoveries.Load() != 1 || calls.Load() != 0 {
		t.Fatal("normal discovery changed the saved tool identity", err, discovered.Body.String())
	}

	savedTools := call(t, client, "GET", providerPath+"/tools", "", memberToken, nil)
	status(t, savedTools, 200)
	if err := json.Unmarshal(savedTools.Body.Bytes(), &tools); err != nil || len(tools) != 1 || tools[0].ID != toolID {
		t.Fatal("shared tool list lost the saved identity", err, savedTools.Body.String())
	}
	capabilities := call(t, client, "GET", "/api/v1/access/mcp_server/"+serverID+"/capabilities?child=read_fixture", "", memberToken, nil)
	status(t, capabilities, 200)
	var live struct {
		Operations map[string]access.AccessDecision `json:"operations"`
	}
	if err := json.Unmarshal(capabilities.Body.Bytes(), &live); err != nil ||
		!live.Operations["discover"].Allowed || !live.Operations["invoke"].Allowed ||
		live.Operations["configure"].Allowed || live.Operations["manage_access"].Allowed {
		t.Fatal("shared Wails capabilities did not keep home authority", err, capabilities.Body.String())
	}

	alias := call(t, client, "GET", "/api/v1/mcp/gateway/tools?workspace_id="+shared, "", memberToken, nil)
	status(t, alias, 200)
	var catalog struct {
		Tools []struct {
			Name     string `json:"name"`
			ServerID string `json:"server_id"`
			Tool     string `json:"tool"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(alias.Body.Bytes(), &catalog); err != nil || len(catalog.Tools) != 1 ||
		catalog.Tools[0].Name != "mcp__saved-peer__read_fixture" || catalog.Tools[0].ServerID != serverID ||
		catalog.Tools[0].Tool != "read_fixture" {
		t.Fatal("gateway lost saved alias identity", err, alias.Body.String())
	}

	allowed := call(t, client, "POST", providerPath+"/tools/read_fixture/invoke",
		`{"workspace_id":"`+shared+`","arguments":{}}`, memberToken, nil)
	status(t, allowed, 200)
	if response := jsonBody(t, allowed); response["executed"] != true || response["decision"] != "allowed" ||
		!strings.Contains(allowed.Body.String(), "saved fixture result") || calls.Load() != 1 {
		t.Fatal("shared call did not deliver exactly once", allowed.Body.String())
	}
	requestsBefore := received.Load()
	denied := call(t, client, "POST", "/api/v1/mcp/gateway/invoke",
		`{"workspace_id":"`+unrelated+`","server_id":"`+serverID+`","tool":"read_fixture","arguments":{}}`, memberToken, nil)
	status(t, denied, 403)
	if !strings.Contains(denied.Body.String(), "MCP workspace mismatch") || received.Load() != requestsBefore || calls.Load() != 1 {
		t.Fatal("unreachable workspace caused provider dispatch", denied.Body.String())
	}
	var audited int
	err = store.Reader.QueryRowContext(ctx,
		`SELECT count(*) FROM mcp_call_log WHERE server_id=? AND workspace_id=? AND tool=? AND decision='allowed'`,
		serverID, shared, "read_fixture").Scan(&audited)
	if err != nil || audited != 1 {
		t.Fatal("allowed call audit lost its workspace or identity", err, audited)
	}
	t.Run("invocation and shared activity", func(t *testing.T) {
		path := "/api/v1/mcp/audit?server_id=" + serverID + "&tool=read_fixture&decision=allowed"
		for _, token := range []string{memberToken, rootToken} {
			response := call(t, client, "GET", path, "", token, nil)
			status(t, response, 200)
			var rows []mcp.CallLogRow
			if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil || len(rows) != 1 ||
				rows[0].WorkspaceID == nil || *rows[0].WorkspaceID != shared || rows[0].CallerUserID == nil ||
				*rows[0].CallerUserID != member || rows[0].Decision != "allowed" || !rows[0].OK ||
				strings.Contains(response.Body.String(), headerValue) {
				t.Fatal("mounted activity did not show the authorized result", err, response.Body.String())
			}
		}
	})
	t.Run("saved shared workspace allowlist", func(t *testing.T) {
		const allowlistBodyPrefix = `{"entries":[{"server_id":"`
		policyBody := allowlistBodyPrefix + serverID + `","tool_name":"read_fixture","mode":"deny"}]}`
		sharedPath := "/api/v1/workspaces/" + shared + "/mcp/allowlist"
		unrelatedPath := "/api/v1/workspaces/" + unrelated + "/mcp/allowlist"
		status(t, call(t, client, "PUT", sharedPath, policyBody, memberToken, nil), 204)
		status(t, call(t, client, "PUT", unrelatedPath, policyBody, memberToken, nil), 400)
		saved := call(t, client, "GET", sharedPath, "", memberToken, nil)
		status(t, saved, 200)
		var entries []mcp.AllowlistEntry
		if err := json.Unmarshal(saved.Body.Bytes(), &entries); err != nil || len(entries) != 1 ||
			entries[0].ServerID != serverID || entries[0].ToolName == nil || *entries[0].ToolName != "read_fixture" || entries[0].Mode != "deny" {
			t.Fatal("shared permission did not round trip", err, saved.Body.String())
		}
		sameCatalog := call(t, client, "GET", "/api/v1/mcp/gateway/tools?workspace_id="+shared, "", memberToken, nil)
		status(t, sameCatalog, 200)
		if sameCatalog.Body.String() != alias.Body.String() {
			t.Fatal("workspace invocation permission rewrote discovered metadata")
		}
		deniedByList := call(t, client, "POST", providerPath+"/tools/read_fixture/invoke",
			`{"workspace_id":"`+shared+`","arguments":{}}`, memberToken, nil)
		status(t, deniedByList, 200)
		verdict := jsonBody(t, deniedByList)
		if verdict["executed"] != false || verdict["decision"] != "denied" ||
			verdict["reason"] != "workspace allowlist denies this tool" || received.Load() != requestsBefore {
			t.Fatal("the workspace permission did not stop dispatch", verdict)
		}
		status(t, call(t, client, "PUT", sharedPath, `{"entries":[]}`, memberToken, nil), 204)
	})
	if transport == "sse" {
		var savedTransport, ref string
		err = store.Reader.QueryRowContext(ctx, "SELECT transport,secret_ref FROM mcp_servers WHERE id=?", serverID).Scan(&savedTransport, &ref)
		if err != nil || savedTransport != "sse" || ref != "mcp-"+serverID {
			t.Fatal("adopted SSE unexpectedly changed its saved transport or secret reference", err)
		}
		verifyCredentials()
	}
	if after := mcpReleaseLedgerWitness(t, store.Reader); after != ledgerBefore {
		t.Fatal("mounted MCP changed the preceding SQLx ledger")
	}
	var extensions int
	if err := store.Reader.QueryRow(`SELECT count(*) FROM _otto_go_migrations`).Scan(&extensions); err != nil || extensions != 3 {
		t.Fatal("selected release opener did not keep its distinct Go extension ledger", err, extensions)
	}
}

// Build a clean preceding-profile fixture from the same two pinned source
// directories used by the release opener. Seed rows before closing the
// preceding writer, so the adopted opener sees already-saved MCP data.
func seedMCPReleaseProfile(t *testing.T, path string, seed func(*sql.Tx) error) string {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE _sqlx_migrations (
		version BIGINT PRIMARY KEY, description TEXT NOT NULL,
		installed_on TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		success BOOLEAN NOT NULL, checksum BLOB NOT NULL, execution_time BIGINT NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, dir := range []string{"../state/migrations", "../state/release_migrations"} {
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range files {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".sql") {
				continue
			}
			number, description, ok := strings.Cut(strings.TrimSuffix(name, ".sql"), "_")
			version, err := strconv.Atoi(number)
			if !ok || err != nil {
				t.Fatalf("invalid fixture migration filename %q", name)
			}
			if dir == "../state/migrations" && version > 196 {
				continue
			}
			body, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(string(body)); err != nil {
				_ = tx.Rollback()
				t.Fatalf("preceding migration %s: %v", name, err)
			}
			sum := sha512.Sum384(body)
			if _, err := tx.Exec(`INSERT INTO _sqlx_migrations(version,description,success,checksum,execution_time)
				VALUES(?,?,1,?,?)`, version, strings.ReplaceAll(description, "_", " "), sum[:], version*17); err != nil {
				_ = tx.Rollback()
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			count++
		}
	}
	if count != 258 {
		t.Fatalf("fixture migration count %d, want 258", count)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := seed(tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	witness := mcpReleaseLedgerWitness(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return witness
}

func mcpReleaseLedgerWitness(t *testing.T, db *sql.DB) string {
	t.Helper()
	var witness string
	if err := db.QueryRow(`SELECT group_concat(record,';') FROM (
		SELECT json_array(version,description,installed_on,success,hex(checksum),execution_time) record
		FROM _sqlx_migrations ORDER BY version
	)`).Scan(&witness); err != nil {
		t.Fatal(err)
	}
	return witness
}
