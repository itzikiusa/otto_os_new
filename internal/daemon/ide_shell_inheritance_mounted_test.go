package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/workspaces"
)

func TestMountedIDEShellInheritanceOptOutPreservesEnvironmentAndRejectsStaleEcho(t *testing.T) {
	f := integrated(t, nil)
	ctx := context.Background()
	owner, token := seedAccount(t, f, "shell-owner", true)
	editor, editorToken := seedAccount(t, f, "shell-editor", false)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := workspaces.New(f.store)
	project, err := ws.Create(ctx, "Environment opt-out fixture", root, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.SetMember(ctx, project.ID, editor.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	if err := f.app.grants.SetGrants(ctx, editor.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}

	const route = "/api/v1/ide/environments"
	q := url.Values{"kind": {"local"}, "root": {root}}
	draft := func() map[string]any {
		current := call(t, f.app.handler, http.MethodGet, route+"?"+q.Encode(), "", token, nil)
		status(t, current, http.StatusOK)
		if strings.Contains(current.Body.String(), "private-") {
			t.Fatalf("environment leaked its secret reference: %s", current.Body)
		}
		env := jsonBody(t, current)["env"].(map[string]any)
		env["target"] = map[string]any{"kind": "local", "workspace_id": project.ID, "root": root, "connection_id": nil, "project_folders": []string{root}}
		for _, key := range []string{"kotlin_home", "zig_home", "cpp_toolchain", "dotnet_root", "android_home", "flutter_root", "xcode_developer_dir"} {
			env[key] = nil
		}
		env["network_bridge"] = map[string]any{
			"enabled": false, "k8s_cluster_id": nil, "k8s_namespace": nil, "ssh_tunnel_connection_id": nil,
			"inject_k8s_service_env": true, "containerized": false, "host_mappings": []any{},
		}
		env["inherit_shell_env"] = false
		return env
	}
	encode := func(body map[string]any) string {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	mount := func() map[string]any {
		t.Helper()
		resp := call(t, f.app.handler, http.MethodGet, route+"?"+q.Encode(), "", token, nil)
		status(t, resp, http.StatusOK)
		return jsonBody(t, resp)["env"].(map[string]any)
	}
	fresh := draft()
	status(t, call(t, f.app.handler, http.MethodPut, route, encode(fresh), "", nil), http.StatusUnauthorized)
	status(t, call(t, f.app.handler, http.MethodPut, route, encode(fresh), editorToken, nil), http.StatusForbidden)
	mixed := draft()
	mixed["go_root"] = "/new-sdk"
	status(t, call(t, f.app.handler, http.MethodPut, route, encode(mixed), token, nil), http.StatusConflict)
	if mount()["inherit_shell_env"] != true {
		t.Fatal("an accompanying edit changed the preference")
	}
	resp := call(t, f.app.handler, http.MethodPut, route, encode(fresh), token, nil)
	status(t, resp, http.StatusOK)
	if jsonBody(t, resp)["env"].(map[string]any)["inherit_shell_env"] != false || mount()["inherit_shell_env"] != false {
		t.Fatal("fresh normal Environment Save did not persist the opt-out")
	}

	const before = `[{"key":"MODE","value":"one"},{"key":"TOKEN","secret":true,"secret_ref":"private-before"},{"key":"__otto_other_metadata__","value":"opaque"}]`
	const concurrent = `[{"key":"MODE","value":"two"},{"key":"TOKEN","secret":true,"secret_ref":"private-rotated"},{"key":"__otto_other_metadata__","value":"opaque"}]`
	if _, err := f.store.Writer.ExecContext(ctx, "UPDATE ide_project_environments SET env_vars_json=?, inherit_shell_env=1, workspace_id='durable-workspace' WHERE project_key=?", before, "local:"+root); err != nil {
		t.Fatal(err)
	}
	stale := draft()
	if _, err := f.store.Writer.ExecContext(ctx, "UPDATE ide_project_environments SET env_vars_json=? WHERE project_key=?", concurrent, "local:"+root); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, http.MethodPut, route, encode(stale), token, nil), http.StatusConflict)
	if mount()["inherit_shell_env"] != true {
		t.Fatal("stale echo changed the preference")
	}

	fresh = draft()
	// The modal omits has_secret when its value is false.
	delete(fresh["env_vars"].([]any)[0].(map[string]any), "has_secret")
	resp = call(t, f.app.handler, http.MethodPut, route, encode(fresh), token, nil)
	status(t, resp, http.StatusOK)
	if strings.Contains(resp.Body.String(), "private-") {
		t.Fatal("Save revealed a secret reference")
	}
	status(t, call(t, f.app.handler, http.MethodPut, route, encode(fresh), token, nil), http.StatusOK)
	var stored, workspace string
	var setting int
	if err := f.store.Reader.QueryRowContext(ctx, "SELECT env_vars_json,workspace_id,inherit_shell_env FROM ide_project_environments WHERE project_key=?", "local:"+root).Scan(&stored, &workspace, &setting); err != nil {
		t.Fatal(err)
	}
	if stored != concurrent || workspace != "durable-workspace" || setting != 0 {
		t.Fatal("opt-out did not retain the exact concurrent metadata")
	}
}
