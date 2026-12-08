package mcphttp

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"otto/internal/mcp"
)

func TestMountedMCPCreateAppliesInitialScopeBeforeSavingSecrets(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if _, err := f.store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)
		VALUES('other','other','/fixture/other','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	const route = "/api/v1/workspaces/ws/mcp/servers"
	create := func(label, payload string) mcp.ServerDetail {
		t.Helper()
		response := f.request(t, "root", http.MethodPost, route, payload)
		var value mcp.ServerDetail
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &value) != nil ||
			strings.Contains(response.Body.String(), "inert-scope-credential") {
			t.Fatalf("%s CP2 did not return public saved metadata, status=%d", label, response.Code)
		}
		return value
	}
	const shared = `{"name":"fixture-shared","transport":"sse","url":"http://127.0.0.1:1/events","enabled":false,
		"secret_headers":{"X-Fixture":"inert-scope-credential"},"all_workspaces":false,"shared_workspace_ids":["other","ws","other"]}`
	if denied := f.request(t, "editor", http.MethodPost, route, shared); denied.Code != http.StatusForbidden {
		t.Fatalf("same-workspace Editor acquired an owner-only create, status=%d", denied.Code)
	}
	created := create("explicit share", shared)
	if created.ID == "" || created.WorkspaceID != "ws" || created.AllWorkspaces ||
		!reflect.DeepEqual(created.SharedWorkspaceIDs, []string{"other"}) || created.Enabled ||
		created.Transport != "sse" || !created.HasSecret {
		t.Fatal("ordinary CP2 did not persist the selected initial workspace share")
	}
	library := f.request(t, "root", http.MethodGet, "/api/v1/workspaces/other/mcp/servers", "")
	var rows []mcp.ServerDetail
	if library.Code != http.StatusOK || json.Unmarshal(library.Body.Bytes(), &rows) != nil || len(rows) != 1 || rows[0].ID != created.ID {
		t.Fatal("the initial CP2 share was not immediately visible through ordinary CP1")
	}
	all := create("all-workspaces", `{"name":"fixture-all","command":"/fixture/never-run","all_workspaces":true,"shared_workspace_ids":["ignored"]}`)
	if !all.AllWorkspaces || len(all.SharedWorkspaceIDs) != 0 {
		t.Fatal("all-workspaces did not retain its existing precedence")
	}
	home := create("explicit default", `{"name":"fixture-home","command":"/fixture/never-run","all_workspaces":false,"shared_workspace_ids":[]}`)
	if home.AllWorkspaces || len(home.SharedWorkspaceIDs) != 0 {
		t.Fatal("default creation unexpectedly widened its home")
	}
	rejected := f.request(t, "root", http.MethodPost, route, `{"name":"fixture-invalid","command":"/fixture/never-run",
		"shared_workspace_ids":["missing"],"secret_env":{"X_FIXTURE":"inert-scope-credential"}}`)
	if rejected.Code != http.StatusBadRequest || !strings.Contains(rejected.Body.String(), "unknown workspace missing") {
		t.Fatalf("invalid initial scope did not return the established scope problem, status=%d", rejected.Code)
	}
	var count int
	if err := f.store.Reader.QueryRow("SELECT count(*) FROM mcp_servers").Scan(&count); err != nil || count != 3 {
		t.Fatal("invalid initial scope left a saved row", err)
	}
	f.secrets.mu.Lock()
	defer f.secrets.mu.Unlock()
	if len(f.secrets.values) != 1 || !strings.Contains(f.secrets.values["mcp-"+created.ID], "inert-scope-credential") ||
		f.handler.options.Service.PooledClients() != 0 {
		t.Fatal("invalid initial scope wrote credentials or started a provider")
	}
}
