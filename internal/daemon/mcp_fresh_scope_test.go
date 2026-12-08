package daemon

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"otto/internal/core"
)

func TestMCPFreshProfileOwnerCanShareSavedServer(t *testing.T) {
	f := integrated(t, nil)
	_, owner := seedAccount(t, f, "mcp-fresh-owner", true)
	member, memberToken := seedAccount(t, f, "mcp-fresh-shared-editor", false)
	createWorkspace := func(name string) string {
		t.Helper()
		payload, err := json.Marshal(map[string]string{"name": name, "root_path": t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		w := call(t, f.app.handler, "POST", "/api/v1/workspaces", string(payload), owner, nil)
		status(t, w, 200)
		id, ok := jsonBody(t, w)["id"].(string)
		if !ok || id == "" {
			t.Fatal("workspace creation did not return its saved ID")
		}
		return id
	}
	home, shared := createWorkspace("MCP fixture home"), createWorkspace("MCP fixture share")
	// Use the same unrelated home access boundary as the direct lifecycle
	// fixture: this editor has the feature and a shared workspace role only.
	grant := call(t, f.app.handler, "PUT", "/api/v1/users/"+member.ID+"/grants",
		`{"grants":[{"feature":"mcp","capability":"edit"}]}`, owner, nil)
	status(t, grant, 200)
	members := call(t, f.app.handler, "GET", "/api/v1/workspaces/"+shared+"/members", "", owner, nil)
	status(t, members, 200)
	type membership struct {
		UserID string `json:"user_id"`
		Role   string `json:"role"`
	}
	var rows []membership
	if err := json.Unmarshal(members.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	rows = append(rows, membership{UserID: member.ID, Role: "editor"})
	memberBody, err := json.Marshal(map[string]any{"members": rows})
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "PUT", "/api/v1/workspaces/"+shared+"/members", string(memberBody), owner, nil), 200)
	w := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+home+"/mcp/servers",
		`{"name":"saved-peer-fixture","transport":"http","url":"http://127.0.0.1:1/fixture-inert","enabled":false}`,
		owner, nil)
	status(t, w, 200)
	saved := jsonBody(t, w)
	id, ok := saved["id"].(string)
	if !ok || id == "" || saved["managed"] != true || saved["all_workspaces"] != false ||
		!reflect.DeepEqual(saved["shared_workspace_ids"], []any{}) {
		t.Fatal("fixture did not create an ordinary managed saved row")
	}
	route := "/api/v1/mcp/servers/" + id
	body, err := json.Marshal(map[string]any{"shared_workspace_ids": []string{shared}})
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "PATCH", route, string(body), memberToken, nil), 403)
	updated := call(t, f.app.handler, "PATCH", route, string(body), owner, nil)
	if updated.Code == http.StatusBadRequest {
		var problem core.Problem
		if json.Unmarshal(updated.Body.Bytes(), &problem) == nil && problem == (core.Problem{
			Code: "invalid", Message: "invalid: MCP workspace sharing is unavailable for this profile",
		}) {
			t.Fatal("fresh Go profile omitted scope migration 0232")
		}
	}
	status(t, updated, 200)
	assertSaved := func(row map[string]any) {
		t.Helper()
		if row["id"] != id || row["workspace_id"] != home || row["enabled"] != false || row["all_workspaces"] != false ||
			!reflect.DeepEqual(row["shared_workspace_ids"], []any{shared}) {
			t.Fatal("ordinary save changed the server identity or enabled state, or lost its scope")
		}
	}
	assertSaved(jsonBody(t, updated))
	read := call(t, f.app.handler, "GET", route, "", owner, nil)
	status(t, read, 200)
	row, ok := jsonBody(t, read)["server"].(map[string]any)
	if !ok {
		t.Fatal("invalid saved scope readback")
	}
	assertSaved(row)
}
