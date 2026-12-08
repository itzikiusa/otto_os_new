package daemon

import (
	"context"
	"net/http/httptest"
	"testing"

	"otto/internal/auth"
	"otto/internal/secrets"
)

func TestMCPLegacyBootHasRealLaunchersWithoutClaimingHelperActivation(t *testing.T) {
	f := newMCPFoundationFixture(t)
	f.foundation.Close()
	owner, err := composeMCPBoot(context.Background(), newRouter(), f.store, auth.New(f.store), BootOptions{Home: func() (string, bool) { return f.home, true }, Environment: []string{"OTTO_BROWSER_MCP=/captured/browser --private"}})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if owner.launchers == nil || owner.sessionMCP != nil {
		t.Fatal("legacy cleanup capability missing or fake helper activation")
	}
	command, args := owner.launchers.BrowserCommand()
	if command != "/captured/browser" || len(args) != 1 || args[0] != "--private" {
		t.Fatal("launcher did not capture actual configured environment")
	}
}

func TestMCPLegacyRuntimeOwnsFourSourceRoutesAndAdmission(t *testing.T) {
	f := newComposedMCPFixture(t)
	if f.options.LegacyLaunchers == nil || f.runtime.legacy == nil {
		t.Fatal("actual legacy launchers/runtime absent")
	}
	path := "/api/v1/workspaces/" + f.workspace + "/mcp-servers"
	created := call(t, f.handler, "POST", path, `{"name":"legacy-native","command":"never-executed","enabled":true}`, f.token, nil)
	status(t, created, 200)
	id := jsonBody(t, created)["id"].(string)
	status(t, call(t, f.handler, "GET", path, "", f.token, nil), 200)
	item := "/api/v1/mcp-servers/" + id
	status(t, call(t, f.handler, "PATCH", item, `{"enabled":false}`, f.token, nil), 200)
	status(t, call(t, f.handler, "GET", item, "", f.token, nil), 405)
	status(t, call(t, f.handler, "DELETE", item, "", f.token, nil), 204)
	status(t, call(t, f.handler, "GET", "/api/v1/workspaces/"+f.workspace+"/mcp/servers", "", f.token, nil), 200)
	f.runtime.Close()
	response := httptest.NewRecorder()
	f.runtime.serveHTTP(response, httptest.NewRequest("GET", path, nil))
	if response.Code != 503 {
		t.Fatal("closed runtime admitted legacy work", response.Code)
	}
	options := f.options
	options.LegacyLaunchers = nil
	runtime, err := composeMCP(context.Background(), f.boot.store, f.authority, authRoutePolicy{store: f.boot.store, grants: f.boot.app.grants}, f.boot.app.sessions, f.boot.app.eventBus, secrets.NewFileStore(t.TempDir()), options)
	if err == nil {
		runtime.Close()
		t.Fatal("legacy handlers manufactured without actual launchers")
	}
}
