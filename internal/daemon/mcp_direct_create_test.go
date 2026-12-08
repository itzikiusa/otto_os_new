package daemon

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/secrets"
	"otto/internal/settings"
	"otto/internal/workspaces"
)

func TestMountedDirectMCPCreateSavesNativePolicyAndKeepsGovernedDefault(t *testing.T) {
	if !mcp.ProviderTransportCompiled {
		t.Skip("installed MCP fixture needs provider routes")
	}
	ctx := t.Context()
	store, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := settings.New(store).Put(ctx, "mcp_health_interval_secs", []byte("0")); err != nil {
		t.Fatal(err)
	}
	options := privateFixtureBootOptions(t)
	options.Environment = []string{}
	options.apiOrigin = "http://127.0.0.1:1" // Mounted handler only. There is no listener.
	options.Secrets = secrets.NewFileStore(t.TempDir())
	app, err := newApplication(ctx, store, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	owner, token := seedAccount(t, &bootFixture{app: app, store: store, options: options}, "direct-fixture-owner", true)
	ws, err := workspaces.New(store).Create(ctx, "Direct fixture", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID
	legacyRepo, policies := mcprepo.NewLegacy(store), access.NewResourceAccessRepo(store)
	for _, old := range []struct {
		name    string
		managed bool
	}{{"preceding-native", false}, {"previous-go-legacy", true}} {
		row, err := legacyRepo.Create(ctx, mcp.NewLegacyServer{
			WorkspaceID: ws.ID, Name: old.name, Command: "/fixture/never-execute", Enabled: true, CreatedBy: owner.ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Writer.ExecContext(ctx, `UPDATE mcp_servers SET managed=? WHERE id=?`, old.managed, row.ID); err != nil {
			t.Fatal(err)
		}
		policy, err := policies.GetLivePolicy(ctx, access.MCPServer, row.ID)
		if err != nil {
			t.Fatal(err)
		}
		policy.Mode = access.Legacy
		if _, err := policies.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: owner.ID}); err != nil {
			t.Fatal(err)
		}
	}

	direct := call(t, app.handler, http.MethodPost, base+"/mcp-servers",
		`{"name":"fixture-direct","command":"/fixture/never-execute","enabled":true,"env":{"PRIVATE_FIXTURE":"omit"},"secret_env":{"PRIVATE_FIXTURE":"synthetic-value"}}`, token, nil)
	status(t, direct, http.StatusOK)
	nativeID := jsonBody(t, direct)["id"].(string)
	created := jsonBody(t, direct)
	if strings.Contains(direct.Body.String(), "synthetic-value") || created["env"].(map[string]any)["PRIVATE_FIXTURE"] != nil ||
		created["secret_ref"] != "mcp-"+nativeID {
		t.Fatal("Direct response exposed credential material")
	}
	assertMode := func(id string, managed bool, mode access.AccessMode) {
		t.Helper()
		saved := call(t, app.handler, http.MethodGet, "/api/v1/mcp/servers/"+id, "", token, nil)
		status(t, saved, http.StatusOK)
		wire := jsonBody(t, saved)["server"].(map[string]any)
		if wire["managed"] != managed || wire["transport"] != "stdio" || wire["enabled"] != true {
			t.Fatalf("saved %s: want managed=%t, enabled stdio; got managed=%v transport=%v enabled=%v", mode, managed, wire["managed"], wire["transport"], wire["enabled"])
		}
		policy, err := policies.GetLivePolicy(ctx, access.MCPServer, id)
		if err != nil || policy.Mode != mode || len(policy.Rules) != 1 ||
			policy.Rules[0].SubjectKind != access.SubjectUser || policy.Rules[0].SubjectID != owner.ID ||
			policy.Rules[0].Effect != access.Allow || len(policy.Rules[0].GrantableOperations) != 0 ||
			!slices.Equal(policy.Rules[0].Operations, access.OperationsFor(access.MCPServer)) {
			t.Fatalf("saved %s owner policy differs (read error %v)", mode, err)
		}
	}
	assertMode(nativeID, false, access.Legacy)

	governed := call(t, app.handler, http.MethodPost, base+"/mcp/servers",
		`{"name":"fixture-governed","transport":"stdio","command":"/fixture/never-execute","enabled":true}`, token, nil)
	status(t, governed, http.StatusOK)
	assertMode(jsonBody(t, governed)["id"].(string), true, access.Enforced)

	enabled, err := mcprepo.NewEnabledProvider(legacyRepo, options.Secrets).EnabledServers(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, server := range enabled {
		got = append(got, server.Name)
		if server.Name == "fixture-direct" && server.Env["PRIVATE_FIXTURE"] != "synthetic-value" {
			t.Fatal("native provider did not resolve the unchanged secret reference")
		}
	}
	if !slices.Equal(got, []string{"fixture-direct", "preceding-native", "previous-go-legacy"}) {
		t.Fatalf("unexpected enabled native projection: %v", got)
	}
}
