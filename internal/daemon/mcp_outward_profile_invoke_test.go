package daemon

import (
	"net/http"
	"otto/internal/auth"
	"strings"
	"testing"
)

func TestMountedMCPInvokeRechecksExplicitProfileBeforeGovernance(t *testing.T) {
	ctx := t.Context()
	store, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	options := privateFixtureBootOptions(t)
	options.apiOrigin = "http://127.0.0.1:1"
	app, err := newApplication(ctx, store, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	f := &bootFixture{app: app, store: store, options: options}
	owner, token := seedAccount(t, f, "cp26-profile-fixture", true)
	write := call(t, app.handler, "PATCH", "/api/v1/mcp/otto-server",
		`{"enabled":true,"tools":["otto.list_workspaces","otto.list_sessions"]}`, token, nil)
	if write.Code != http.StatusOK {
		t.Fatalf("synthetic Otto catalog setup returned %d", write.Code)
	}
	saved := call(t, app.handler, http.MethodPost, "/api/v1/mcp/profiles",
		`{"name":"CP26 narrowing fixture","include_tools":["list_workspaces"],"exclude_tools":["list_workspaces"]}`, token, nil)
	if saved.Code != http.StatusCreated {
		t.Fatalf("synthetic profile creation returned %d", saved.Code)
	}
	profile, _ := jsonBody(t, saved)["id"].(string)
	if profile == "" {
		t.Fatal("missing synthetic profile ID")
	}
	tools := []string{"list_workspaces"}
	bearer, _, err := auth.New(store).IssueMCPTokenWithScope(ctx, owner.ID, nil, auth.MCPScope{Tools: &tools, AllowWrites: false})
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/mcp/otto-tools/invoke"
	const args = `"tool":"otto.list_workspaces","dry_run":true`
	for _, tc := range []struct {
		query, input, text string
		want               int
	}{
		{"", `{` + args + `,"profile":"` + profile + `"}`, "is not in the MCP profile", http.StatusForbidden},
		{"?profiles=" + profile, `{` + args + `}`, "is not in the MCP profile", http.StatusForbidden},
		{"?profile=" + profile, `{` + args + `,"profile":"full"}`, "conflicting profile parameters", http.StatusBadRequest},
		{"?profile=", `{` + args + `}`, "empty MCP profile parameter", http.StatusBadRequest},
		{"", `{` + args + `,"profile":"full,missing-cp26-fixture"}`, "mcp profile", http.StatusNotFound},
	} {
		w := call(t, app.handler, http.MethodPost, path+tc.query, tc.input, bearer, nil)
		if w.Code != tc.want || !strings.Contains(w.Body.String(), tc.text) {
			t.Fatalf("profile admission got %d %s", w.Code, w.Body.String())
		}
	}
	var count int
	if err := store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM mcp_call_log WHERE tool='otto.list_workspaces'`).Scan(&count); err != nil || count != 0 {
		t.Fatal("profile refusal reached governed invocation", count, err)
	}
	for _, input := range []string{`{` + args + `}`, `{` + args + `,"profile":"full"}`} {
		w := call(t, app.handler, http.MethodPost, path, input, bearer, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("normally admitted dry run got %d %s", w.Code, w.Body.String())
		}
		reply := jsonBody(t, w)
		if reply["decision"] != "dry_run" || reply["executed"] != false {
			t.Fatal("profile changed the existing governed dry run")
		}
	}
	w := call(t, app.handler, http.MethodPost, path, `{"tool":"otto.list_sessions","profile":"full","dry_run":true}`, bearer, nil)
	if w.Code != http.StatusOK || jsonBody(t, w)["decision"] != "denied" || !strings.Contains(w.Body.String(), "token scope:") {
		t.Fatal("profile widened a scoped MCP credential")
	}
}
