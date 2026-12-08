package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/auth"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

// Coordinator application-switch gate: helper constructors alone do not prove
// actual source HTTP routes are mounted. This stays offgraph until root wiring.
func TestMCPRootActualMountWithPATAndWorkspace(t *testing.T) {
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Secrets = secrets.NewFileStore(t.TempDir())
		home := t.TempDir()
		options.Home = func() (string, bool) { return home, true }
	})
	user, token := seedAccount(t, f, "mcp-root-mount", true)
	workspace, err := workspaces.New(f.store).Create(context.Background(), "MCP root mount", t.TempDir(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/workspaces/" + workspace.ID + "/mcp/servers", "/api/v1/workspaces/" + workspace.ID + "/mcp-servers"} {
		response := call(t, f.app.handler, "GET", path, "", token, nil)
		if response.Code != 200 {
			t.Fatalf("actual application missing source MCP mount %s: %d", path, response.Code)
		}
	}
}

func TestMCPRootReadOnlySessionUsesSourcePOSTAllowlist(t *testing.T) {
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Secrets = secrets.NewFileStore(t.TempDir())
		home := t.TempDir()
		options.Home = func() (string, bool) { return home, true }
	})
	user, _ := seedAccount(t, f, "mcp-root-readonly", true)
	workspace, err := workspaces.New(f.store).Create(context.Background(), "MCP source readonly", t.TempDir(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	row, err := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: workspace.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Readonly source fixture", CWD: workspace.RootPath, CreatedBy: user.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := auth.New(f.store).IssueSessionAPIToken(context.Background(), user.ID, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = settings.New(f.store).Put(context.Background(), "mcp_otto_server_enabled", []byte("true")); err != nil {
		t.Fatal(err)
	}
	// Source allowlists the POST envelope; actual outward authorization then
	// checks this read-only native tool. A real dry-run avoids a selfcall to an
	// unbound test origin without inventing a success backend.
	response := call(t, f.app.handler, "POST", "/api/v1/mcp/otto-tools/invoke", `{"tool":"otto.list_workspaces","arguments":{},"dry_run":true}`, token, nil)
	if response.Code != 200 {
		t.Fatalf("source readonly POST exception missing: %d %s", response.Code, response.Body.String())
	}
	response = call(t, f.app.handler, "POST", "/api/v1/workspaces/"+workspace.ID+"/mcp-servers", `{"name":"synthetic","command":"never-executed"}`, token, nil)
	if response.Code != 403 || !strings.Contains(response.Body.String(), "this agent session is read-only") {
		t.Fatalf("actual readonly mutation not denied at source guard: %d %s", response.Code, response.Body.String())
	}
}
