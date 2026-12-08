//go:build otto_mcp_provider_disabled

package daemon

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/secrets"
	"otto/internal/settings"
	"otto/internal/workspaces"
)

func TestMCPProviderOmittedEditionPreservesSavedDataAndGenericTools(t *testing.T) {
	ctx := t.Context()
	fence := &mcpEditionSecretFence{SecretStore: secrets.NewFileStore(t.TempDir())}
	helper := filepath.Join(t.TempDir(), "inert-mcp-tools")
	if err := os.WriteFile(helper, []byte("constructor-only fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	store, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	options := privateFixtureBootOptions(t)
	options.Environment = []string{"OTTO_MCP_EDITION=enabled"}
	options.Secrets = fence
	options.MCPToolsBinary = helper
	// These direct handler calls need an origin for composition but never dial it.
	options.apiOrigin = "http://127.0.0.1:1"
	app, err := newApplication(ctx, store, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	f := &bootFixture{app: app, store: store, options: options}
	if mcp.ProviderTransportCompiled || !f.app.mcpBoot.installedDisabled || f.app.mcpBoot.sessionMCP == nil {
		t.Fatal("compile-time provider gate or generic session helper wiring is wrong")
	}
	owner, token := seedAccount(t, f, "mcp-no-provider-owner", true)
	unrelated, unrelatedToken := seedAccount(t, f, "mcp-no-provider-unrelated", false)
	if err := f.app.grants.SetGrants(ctx, unrelated.ID, []access.Grant{{Feature: access.Mcp, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "saved provider fixture", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	registry := mcprepo.NewRegistry(f.store)
	server, err := registry.Create(ctx, mcp.NewServerRow{WorkspaceID: ws.ID, Name: "preceding-server",
		Transport: "stdio", Command: "/fixture/never-execute", Enabled: true,
		InjectionRisk: "medium", DefaultToolAccess: "allow", CreatedBy: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	ref := "mcp-" + server.ID
	synthetic := `{"env":{"TOKEN":"edition-fixture-secret"},"headers":{}}`
	if err := fence.Put(ref, synthetic); err != nil {
		t.Fatal(err)
	}
	if err := registry.SetSecretMeta(ctx, server.ID, &ref, []string{"TOKEN"}, []string{}); err != nil {
		t.Fatal(err)
	}
	if err := mcprepo.NewTools(f.store).UpsertDiscovered(ctx, server.ID, []mcp.DiscoveredTool{
		{Name: "fixture_read", RiskLabel: "read", InjectionRisk: "low"},
	}); err != nil {
		t.Fatal(err)
	}
	legacyRepo := mcprepo.NewLegacy(f.store)
	legacy, err := legacyRepo.Create(ctx, mcp.NewLegacyServer{WorkspaceID: ws.ID, Name: "preceding-native",
		Command: "/fixture/never-execute", Enabled: true, CreatedBy: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.New(f.store).Put(ctx, settings.OttoMCPEnabledKey, []byte("true")); err != nil {
		t.Fatal(err)
	}
	profiles := mcprepo.NewProfiles(f.store)
	p, err := profiles.Create(ctx, mcp.ProfileFields{Name: "Saved profile", IncludeTools: []string{"retired_fixture_tool"},
		ExcludeTools: []string{"query_db_readonly"}}, &owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := profiles.SetDefault(ctx, p.ID)
	if err != nil || !reflect.DeepEqual(profile.IncludeTools, []string{"retired_fixture_tool"}) {
		t.Fatal("fixture could not persist its retired profile selection", err)
	}

	serverPath := "/api/v1/mcp/servers/" + server.ID
	workspace := "/api/v1/workspaces/" + ws.ID
	for _, route := range []struct{ method, path, body string }{
		{http.MethodGet, workspace + "/mcp/servers", ""},
		{http.MethodGet, workspace + "/mcp-servers", ""},
		{http.MethodGet, serverPath, ""},
		{http.MethodGet, serverPath + "/tools", ""},
		{http.MethodPost, serverPath + "/discover", ""},
		{http.MethodPost, serverPath + "/health", ""},
		{http.MethodPost, serverPath + "/tools/fixture_read/invoke", `{"arguments":{}}`},
		{http.MethodPost, "/api/v1/mcp/gateway/invoke", fmt.Sprintf(`{"server_id":%q,"workspace_id":%q,"tool":"fixture_read"}`, server.ID, ws.ID)},
	} {
		response := call(t, f.app.handler, route.method, route.path, route.body, token, nil)
		status(t, response, http.StatusServiceUnavailable)
		if !strings.Contains(response.Body.String(), `"code":"feature_disabled"`) {
			t.Fatal("edition gate did not return a fixed refusal")
		}
	}
	status(t, call(t, f.app.handler, http.MethodPost, serverPath+"/discover", "", "", nil), http.StatusUnauthorized)
	gateway := "/api/v1/mcp/gateway/tools?workspace_id=" + ws.ID
	status(t, call(t, f.app.handler, http.MethodGet, gateway, "", unrelatedToken, nil), http.StatusForbidden)
	list := call(t, f.app.handler, http.MethodGet, gateway, "", token, nil)
	status(t, list, http.StatusOK)
	if list.Body.String() != `{"tools":[]}` {
		t.Fatal("excluded provider rows appeared in the gateway")
	}
	status(t, call(t, f.app.handler, http.MethodGet, "/api/v1/mcp/otto-server/enabled", "", token, nil), http.StatusOK)
	status(t, call(t, f.app.handler, http.MethodGet, workspace+"/mcp/session-attach", "", token, nil), http.StatusOK)
	if _, err := f.app.mcp.service.Discover(ctx, server.ID); err == nil {
		t.Fatal("excluded service admitted provider discovery")
	}
	f.app.mcp.service.HealthSweep(ctx)
	if fence.reads.Load() != 0 || f.app.mcp.service.PooledClients() != 0 {
		t.Fatal("excluded provider touched credentials or acquired a client")
	}
	gotNative, err := legacyRepo.Get(ctx, legacy.ID)
	if err != nil || !reflect.DeepEqual(legacy, gotNative) {
		t.Fatal("retained native server changed", err)
	}
	gotProfile, err := profiles.Default(ctx)
	if err != nil || !reflect.DeepEqual(profile, gotProfile) {
		t.Fatal("retained profile changed", err)
	}
	var gotRef string
	if err := f.store.Reader.QueryRowContext(ctx, `SELECT secret_ref FROM mcp_servers WHERE id=? AND enabled=1`, server.ID).Scan(&gotRef); err != nil || gotRef != ref {
		t.Fatal("retained server or credential reference changed", err)
	}
	if data, ok, err := fence.SecretStore.Get(gotRef); err != nil || !ok || data != synthetic {
		t.Fatal("retained fixture credential is unavailable", err)
	}
}
