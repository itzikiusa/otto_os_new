package daemon

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Stops even an incorrectly admitted provider call before transport setup.
type mcpEditionSecretFence struct {
	secrets.SecretStore
	reads              atomic.Int32
	allowFreshRefCheck atomic.Bool
	checkedFreshRef    atomic.Pointer[string]
}

func (f *mcpEditionSecretFence) Get(key string) (string, bool, error) {
	if strings.HasPrefix(key, "mcp-") {
		if f.allowFreshRefCheck.CompareAndSwap(true, false) {
			// Direct create probes one new reference before staging its secret.
			// Even during setup, the fence never returns a stored MCP secret.
			if _, found, err := f.SecretStore.Get(key); err == nil && !found {
				f.checkedFreshRef.Store(&key)
				return "", false, nil
			}
		}
		f.reads.Add(1)
		return "", false, errors.New("synthetic provider credential checkout fence")
	}
	return f.SecretStore.Get(key)
}

func TestInstalledMCPEditionSavedLibraryAndReopen(t *testing.T) {
	if !mcp.ProviderTransportCompiled {
		t.Skip("default-to-disabled-to-default cycle requires the default build")
	}
	ctx := t.Context()
	fence := &mcpEditionSecretFence{SecretStore: secrets.NewFileStore(t.TempDir())}
	helper := filepath.Join(t.TempDir(), "inert-otto-tool-helper")
	if err := os.WriteFile(helper, []byte("constructor-only fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(s *state.Store, o *BootOptions) {
		o.Environment = []string{}
		o.Secrets = fence
		o.MCPToolsBinary = helper
		if err := settings.New(s).Put(ctx, "mcp_health_interval_secs", []byte("86400")); err != nil {
			t.Fatal(err)
		}
	})
	user, token := seedAccount(t, f, "mcp-edition-owner", true)
	cwd := t.TempDir()
	ws, err := workspaces.New(f.store).Create(ctx, "MCP Edition fixture", cwd, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	workspace := "/api/v1/workspaces/" + ws.ID
	library, legacyPath := workspace+"/mcp/servers", workspace+"/mcp-servers"
	managed := `{"name":"saved-managed","transport":"http","url":"http://127.0.0.1:1","enabled":true,"secret_headers":{"Authorization":"fixture-managed-secret"}}`
	legacy := `{"name":"saved-native","command":"/fixture/never-execute","enabled":true,"secret_env":{"TOKEN":"fixture-native-secret"}}`
	api := func(a *application, method, path, body string, want int) string {
		t.Helper()
		res := call(t, a.handler, method, path, body, token, nil)
		status(t, res, want)
		return res.Body.String()
	}
	created := call(t, f.app.handler, http.MethodPost, library, managed, token, nil)
	status(t, created, http.StatusOK)
	serverID, ok := jsonBody(t, created)["id"].(string)
	if !ok || serverID == "" {
		t.Fatal("managed fixture save returned no server ID")
	}
	fence.allowFreshRefCheck.Store(true)
	old := call(t, f.app.handler, http.MethodPost, legacyPath, legacy, token, nil)
	fence.allowFreshRefCheck.Store(false)
	status(t, old, http.StatusOK)
	legacyID, ok := jsonBody(t, old)["id"].(string)
	if !ok || legacyID == "" {
		t.Fatal("native fixture save returned no server ID")
	}
	if ref := fence.checkedFreshRef.Load(); ref == nil || *ref != "mcp-"+legacyID ||
		fence.reads.Load() != 0 || f.app.mcp.service.PooledClients() != 0 {
		t.Fatal("Direct save did not limit its credential lookup to the new absent reference")
	}
	saved := "/api/v1/mcp/servers/" + serverID
	native := "/api/v1/mcp-servers/" + legacyID
	discover := saved + "/discover"
	tools := mcprepo.NewTools(f.store)
	if err := tools.UpsertDiscovered(ctx, serverID, []mcp.DiscoveredTool{{Name: "fixture_read", RiskLabel: "read", InjectionRisk: "low"}}); err != nil {
		t.Fatal(err)
	}
	tool, err := tools.GetByName(ctx, serverID, "fixture_read")
	if err != nil {
		t.Fatal(err)
	}
	attachBody := []byte(fmt.Sprintf("{%q:true}", ws.ID))
	if err := settings.New(f.store).Put(ctx, settings.OttoMCPEnabledKey, attachBody); err != nil {
		t.Fatal(err)
	}
	savedReads := []string{library, saved, saved + "/tools", legacyPath, workspace + "/mcp/session-attach", "/api/v1/mcp/otto-server/enabled"}
	snapshots := make(map[string]string, len(savedReads))
	for _, route := range savedReads {
		snapshots[route] = api(f.app, http.MethodGet, route, "", http.StatusOK)
	}
	gateway := "/api/v1/mcp/gateway/tools?workspace_id=" + ws.ID
	if b := api(f.app, http.MethodGet, gateway, "", http.StatusOK); !strings.Contains(b, "mcp__saved-managed__fixture_read") {
		t.Fatal("default edition did not advertise the saved enabled tool")
	}
	api(f.app, http.MethodPost, discover, "", http.StatusConflict)
	if fence.reads.Load() != 1 || f.app.mcp.service.PooledClients() != 0 {
		t.Fatal("positive Discover did not reach exactly one safe credential fence")
	}
	f.app.Close()

	open := func(environment []string) *application {
		t.Helper()
		options := f.options
		options.Environment = environment
		a, err := newApplication(ctx, f.store, options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		return a
	}
	disabled := open([]string{"OTTO_MCP_EDITION=disabled"})
	denied := []struct{ method, path, body string }{
		{http.MethodGet, library, ""},
		{http.MethodHead, library, ""},
		{http.MethodPost, library, managed},
		{http.MethodGet, saved, ""},
		{http.MethodPatch, saved, `{"enabled":false}`},
		{http.MethodDelete, saved, ""},
		{http.MethodPost, discover, ""},
		{http.MethodPost, saved + "/health", ""},
		{http.MethodGet, saved + "/tools", ""},
		{http.MethodPost, saved + "/tools/fixture_read/invoke", `{"arguments":{}}`},
		{http.MethodPatch, "/api/v1/mcp/tools/" + tool.ID, `{"enabled":false}`},
		{http.MethodGet, workspace + "/mcp/allowlist", ""},
		{http.MethodPut, workspace + "/mcp/allowlist", "[]"},
		{http.MethodGet, "/api/v1/mcp/policies", ""},
		{http.MethodPost, "/api/v1/mcp/policies", "{}"},
		{http.MethodPatch, "/api/v1/mcp/policies/fixture", "{}"},
		{http.MethodDelete, "/api/v1/mcp/policies/fixture", ""},
		{http.MethodGet, "/api/v1/mcp/policies/export", ""},
		{http.MethodPost, "/api/v1/mcp/policies/import", "{}"},
		{http.MethodPost, "/api/v1/mcp/policies/evaluate", "{}"},
		{http.MethodGet, legacyPath, ""},
		{http.MethodPost, legacyPath, legacy},
		{http.MethodPatch, native, `{"enabled":false}`},
		{http.MethodDelete, native, ""},
		{http.MethodPost, "/api/v1/mcp/gateway/invoke", fmt.Sprintf(`{"server_id":%q,"workspace_id":%q,"tool":"fixture_read"}`, serverID, ws.ID)},
	}
	for _, op := range denied {
		body := api(disabled, op.method, op.path, op.body, http.StatusServiceUnavailable)
		if op.method != http.MethodHead && body != `{"code":"feature_disabled","message":"installed MCP runtime is disabled in this edition"}` {
			t.Fatalf("unexpected disabled response for %s %s", op.method, op.path)
		}
	}
	status(t, call(t, disabled.handler, http.MethodPost, discover, "", "", nil), http.StatusUnauthorized)
	if b := api(disabled, http.MethodGet, gateway, "", http.StatusOK); b != `{"tools":[]}` {
		t.Fatal("disabled gateway advertised saved providers")
	}
	for _, route := range savedReads[4:] {
		if api(disabled, http.MethodGet, route, "", http.StatusOK) != snapshots[route] {
			t.Fatal("generic host session MCP state changed")
		}
	}
	if b := api(disabled, http.MethodPost, "/api/v1/mcp/http", `{"id":1,"method":"ping"}`, http.StatusOK); !strings.Contains(b, `"result":{}`) {
		t.Fatal("generic outward protocol is unavailable")
	}
	if _, err := disabled.mcp.service.Discover(ctx, serverID); err == nil || fence.reads.Load() != 1 {
		t.Fatal("direct disabled service discovery bypassed admission")
	}
	disabled.mcp.service.HealthSweep(ctx)
	row, err := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{
		WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "claude", CWD: cwd, CreatedBy: user.ID, Title: "isolated MCP launcher",
	})
	if err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(cwd, ".mcp.json")
	previous := `{"mcpServers":{"saved-native":{"command":"/fixture/never-execute"},"independent":{"command":"/fixture/unmanaged"}},"ottoManagedServers":["saved-native"]}`
	if err := os.WriteFile(launcher, []byte(previous), 0600); err != nil {
		t.Fatal(err)
	}
	injection, err := disabled.mcpBoot.sessionMCP.Prepare(ctx, row, nil)
	if err != nil {
		t.Fatal(err)
	}
	var sessionToken string
	for _, field := range injection.Env {
		if field[0] == "OTTO_MCP_TOKEN" {
			sessionToken = field[1]
		}
	}
	if sessionToken == "" {
		t.Fatal("generic Otto session helper did not receive managed authority")
	}
	status(t, call(t, disabled.handler, http.MethodGet, "/api/v1/mcp/otto-server/enabled", "", sessionToken, nil), http.StatusOK)
	body, err := os.ReadFile(launcher)
	if err != nil || !strings.Contains(string(body), `"otto"`) || !strings.Contains(string(body), `"independent"`) || strings.Contains(string(body), `"saved-native"`) {
		t.Fatal("disabled launcher changed generic or unmanaged entries, or retained the saved provider")
	}
	if fence.reads.Load() != 1 || disabled.mcp.service.PooledClients() != 0 {
		t.Fatal("disabled edition reached a saved secret or provider transport")
	}
	disabled.Close()

	reopened := open([]string{})
	for _, route := range savedReads {
		if api(reopened, http.MethodGet, route, "", http.StatusOK) != snapshots[route] {
			t.Fatal("ordinary reopen changed saved state", route)
		}
	}
	if b := api(reopened, http.MethodGet, gateway, "", http.StatusOK); !strings.Contains(b, "mcp__saved-managed__fixture_read") {
		t.Fatal("re-enabled runtime lost the original saved tool")
	}
	for _, id := range []string{serverID, legacyID} {
		var ref string
		if err := f.store.Reader.QueryRowContext(ctx, `SELECT secret_ref FROM mcp_servers WHERE id=?`, id).Scan(&ref); err != nil || ref != "mcp-"+id {
			t.Fatal("stable saved credential reference changed", err)
		}
		if _, found, err := fence.SecretStore.Get(ref); err != nil || !found {
			t.Fatal("saved synthetic credential disappeared", err)
		}
	}
	if raw, err := settings.New(f.store).Get(ctx, settings.OttoMCPEnabledKey); err != nil || string(raw) != string(attachBody) {
		t.Fatal("saved session attachment setting changed", err)
	}
	api(reopened, http.MethodPost, discover, "", http.StatusConflict)
	if fence.reads.Load() != 2 || reopened.mcp.service.PooledClients() != 0 {
		t.Fatal("warm reopen failed to restore ordinary Discover admission")
	}
}
