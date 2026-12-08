package daemon

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestIntegratedThreadFlowPresetCRUD(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "otto.db")
	open := func() *bootFixture {
		store, err := state.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		options := privateFixtureBootOptions(t)
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			store.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		options.apiOrigin = "http://" + listener.Addr().String()
		app, err := newApplication(ctx, store, options)
		if err != nil {
			store.Close()
			t.Fatal(err)
		}
		return &bootFixture{app: app, store: store, options: options}
	}
	f := open()
	closeFixture := func() {
		f.app.Close()
		if err := f.store.Close(); err != nil {
			t.Error(err)
		}
	}
	defer closeFixture()

	root, rootToken := seedAccount(t, f, "preset-crud-root", true)
	editor, editorToken := seedAccount(t, f, "preset-crud-editor", false)
	viewer, viewerToken := seedAccount(t, f, "preset-crud-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "preset-crud-outsider", false)
	missing, missingToken := seedAccount(t, f, "preset-crud-no-agent-grant", false)
	ws := workspaces.New(f.store)
	owned, err := ws.Create(ctx, "Preset owned", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, err := ws.Create(ctx, "Preset unrelated", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{editor.ID, viewer.ID, outsider.ID} {
		if err := f.app.grants.SetGrants(ctx, user, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, member := range []struct {
		id, ws string
		role   workspaces.Role
	}{{editor.ID, owned.ID, workspaces.Editor}, {editor.ID, other.ID, workspaces.Editor},
		{viewer.ID, owned.ID, workspaces.Viewer}, {missing.ID, owned.ID, workspaces.Editor}} {
		if err := ws.SetMember(ctx, member.ws, member.id, member.role); err != nil {
			t.Fatal(err)
		}
	}

	const endpoint = "/api/v1/thread-flows/presets"
	const step = `{"key":"plan","title":"Plan","kind":"plan","enabled":true,"skippable":true,"delegate_to_ai":false,"multi_model":false,"budget_secs":50,"description":"fixture"}`
	body := func(workspace, name, shortcut string) string {
		return `{"workspace_id":` + workspace + `,"name":"` + name + `","shortcut":"` + shortcut + `","config":{"steps":[` + step +
			`],"roles":{"planner":{"provider":"fixture-provider","model":"fixture-model","effort":"medium"}}}}`
	}
	scope := `"` + owned.ID + `"`
	request := func(method, route, token, data string, want int, config func(*http.Request)) *httptest.ResponseRecorder {
		t.Helper()
		response := call(t, f.app.handler, method, route, data, token, config)
		status(t, response, want)
		return response
	}
	// The first mutation receives 405 from the verified LIST-only base.
	created := jsonBody(t, request("POST", endpoint, editorToken, body(scope, "Private preset", "/custom"), 201, nil))
	id, ok := created["id"].(string)
	if !ok || id == "" || created["workspace_id"] != owned.ID || created["category"] != "custom" ||
		created["icon"] != "split" || created["description"] != "" || created["builtin"] != false || created["created_by"] != nil {
		t.Fatal(created)
	}
	if _, exists := created["created_by"]; exists {
		t.Fatal("private creator was serialized")
	}
	custom := endpoint + "/" + id
	builtin := endpoint + "/feature-implementation"
	firstCreated := created["created_at"]
	request("POST", endpoint, viewerToken, body(scope, "Viewer no write", "/viewer"), 403, nil)
	request("POST", endpoint, outsiderToken, body(scope, "Outsider no write", "/outsider"), 403, nil)
	request("POST", endpoint, missingToken, body(scope, "Feature missing", "/missing"), 403, nil)
	request("POST", endpoint, "", body(scope, "Anonymous no write", "/anon"), 401, nil)
	request("POST", endpoint, editorToken, body(`"scratch"`, "Scratch no write", "/scratch"), 403, nil)
	request("POST", endpoint, editorToken, body("null", "Global requires root", "/global"), 403, nil)
	request("POST", endpoint, editorToken, body(scope, "Scan conflicting shortcut", "/feat"), 409, nil)
	request("POST", endpoint, editorToken, body(scope, "Scan invalid shortcut", "/UPPER"), 400, nil)
	request("POST", endpoint, editorToken, `{"workspace_id":`+scope+`,"name":"Empty graph","config":{}}`, 400, nil)
	request("POST", endpoint, editorToken, `{"workspace_id":`+scope+`,"name":"Missing config"}`, 422, nil)
	request("POST", endpoint, editorToken, `{"workspace_id":`+scope+`,"name":"Bad step kind","config":{"steps":[`+
		strings.Replace(step, `"kind":"plan"`, `"kind":"unknown"`, 1)+`]}}`, 422, nil)
	request("POST", endpoint, editorToken, body(scope, "Wrong media", "/media"), 415, func(r *http.Request) {
		r.Header.Set("Content-Type", "text/plain")
	})

	request("PUT", custom, outsiderToken, `{"name":"Forbidden"}`, 403, nil)
	request("PUT", builtin, viewerToken, `{"workspace_id":`+scope+`,"name":"Forbidden"}`, 403, nil)
	request("DELETE", custom, viewerToken, "", 403, nil)
	request("PUT", custom, editorToken, `{"workspace_id":"`+other.ID+`","name":"Wrong workspace"}`, 400, nil)
	request("PUT", custom, editorToken, `{"config":[]}`, 400, nil)
	request("PUT", custom, editorToken, `{"config":{"steps":[]}}`, 400, nil)
	request("PUT", custom, editorToken, `{"config":{"roles":null}}`, 400, nil)
	pinned := func(r *http.Request) {
		actor := auth.Context{EffectiveUser: editor, MCPScope: &auth.MCPScope{WorkspaceID: &other.ID}}
		*r = *r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, actor))
	}
	request("PUT", custom, editorToken, `{"name":"Wrong workspace pin"}`, 403, pinned)
	restrictedRoot := func(r *http.Request) {
		actor := auth.Context{EffectiveUser: root, MCPScope: &auth.MCPScope{WorkspaceID: &owned.ID}}
		*r = *r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, actor))
	}
	request("PUT", builtin, rootToken, `{"name":"Workspace tool cannot edit global"}`, 403, restrictedRoot)
	share := func(r *http.Request) {
		actor := auth.Context{EffectiveUser: root, Scope: &auth.SessionScope{}}
		*r = *r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, actor))
	}
	request("DELETE", custom, rootToken, "", 403, share)
	readonly := func(r *http.Request) {
		notAnAuthorizedWritableSession := "fixture-no-session"
		actor := auth.Context{EffectiveUser: root, ManagedSessionID: &notAnAuthorizedWritableSession}
		*r = *r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, actor))
	}
	request("PUT", custom, rootToken, `{"name":"Read-only managed session"}`, 403, readonly)

	saved := jsonBody(t, request("PUT", custom, editorToken,
		`{"description":"updated","config":{"roles":{"planner":{"model":null,"Provider":"ignored"}},"instructions":"retained local text","Instructions":"ignored"}}`, 200, nil))
	config := saved["config"].(map[string]any)
	planner := config["roles"].(map[string]any)["planner"].(map[string]any)
	if saved["created_at"] != firstCreated || saved["workspace_id"] != owned.ID ||
		saved["shortcut"] != "/custom" || planner["provider"] != "fixture-provider" ||
		planner["model"] != nil || planner["effort"] != "medium" || config["instructions"] != "retained local text" ||
		len(config["steps"].([]any)) != 1 || config["steps"].([]any)[0].(map[string]any)["budget_secs"] != float64(50) {
		t.Fatal(saved)
	}
	saved = jsonBody(t, request("PUT", custom, editorToken, `{"shortcut":null,"workspace_id":null,"name":null,"config":null}`, 200, nil))
	if saved["shortcut"] != nil || saved["name"] != "Private preset" || !reflect.DeepEqual(saved["config"], config) {
		t.Fatal(saved)
	}

	global := jsonBody(t, request("PUT", builtin, rootToken, `{"name":"Global factory customization","config":{"instructions":"global base"}}`, 200, nil))
	local := jsonBody(t, request("PUT", builtin, editorToken, `{"workspace_id":`+scope+`,"name":"Workspace factory customize"}`, 200, nil))
	if global["workspace_id"] != nil || global["id"] != "feature-implementation" || local["workspace_id"] != owned.ID ||
		local["id"] != global["id"] || local["config"].(map[string]any)["instructions"] != "global base" {
		t.Fatal(global, local)
	}
	var owner string
	if err := f.store.Reader.QueryRowContext(ctx, "SELECT created_by FROM thread_flow_presets WHERE id=? AND workspace_id=?",
		"feature-implementation@"+owned.ID, owned.ID).Scan(&owner); err != nil || owner != editor.ID {
		t.Fatal("qualified stored override did not keep editor attribution", err)
	}
	request("PUT", builtin+"%40"+owned.ID, editorToken, `{"name":"Private storage ID"}`, 404, nil)
	request("DELETE", builtin+"%40"+owned.ID, editorToken, "", 404, nil)

	// Independent ordinary HTTP writes race for one shortcut. Only one may commit.
	results := make(chan int, 2)
	for _, name := range []string{"Concurrent A", "Concurrent B"} {
		go func(name string) {
			response := call(t, f.app.handler, "POST", endpoint, body(scope, name, "/exclusive"), editorToken, nil)
			results <- response.Code
		}(name)
	}
	if first, second := <-results, <-results; first+second != 201+409 || first != 201 && second != 201 {
		t.Fatalf("shortcut race committed incorrectly: %d and %d", first, second)
	}

	find := func(query, token, id string) map[string]any {
		t.Helper()
		list := jsonBody(t, request("GET", endpoint+query, token, "", 200, nil))["presets"].([]any)
		for _, item := range list {
			row := item.(map[string]any)
			if row["id"] == id {
				return row
			}
		}
		return nil
	}
	query := "?workspace_id=" + owned.ID
	// A row written using the predecessor's ordinary SQL layout keeps its
	// creator, ID and creation time through the newer update and reopen.
	const predecessorID = "01M90000000000000000000000"
	if _, err := f.store.Writer.ExecContext(ctx, `INSERT INTO thread_flow_presets(id,workspace_id,name,description,
		 category,icon,shortcut,builtin,config_json,created_by,created_at,updated_at)
		 VALUES(?,?,'Previous app preset','retained description','custom','split',NULL,0,?,?,
		 '2026-12-04T03:02:01Z','2026-12-04T03:02:01Z')`,
		predecessorID, owned.ID, `{"steps":[`+step+`]}`, root.ID); err != nil {
		t.Fatal(err)
	}
	predecessor := jsonBody(t, request("PUT", endpoint+"/"+predecessorID, editorToken,
		`{"icon":"star","config":{"instructions":"new notes for existing preset"}}`, 200, nil))
	if predecessor["id"] != predecessorID || predecessor["name"] != "Previous app preset" ||
		predecessor["description"] != "retained description" || predecessor["created_at"] != "2026-12-04T03:02:01Z" ||
		predecessor["config"].(map[string]any)["instructions"] != "new notes for existing preset" {
		t.Fatal("previously stored preset lost information", predecessor)
	}
	if got := find(query, viewerToken, id); !reflect.DeepEqual(got, saved) {
		t.Fatal("saved edit missing in ordinary Workspace list", got)
	}
	closeFixture()
	f = open()
	if got := find(query, viewerToken, id); !reflect.DeepEqual(got, saved) {
		t.Fatal("saved edits changed after cold reopen", got)
	}
	if got := find(query, viewerToken, predecessorID); !reflect.DeepEqual(got, predecessor) {
		t.Fatal("previous app preset changed after reopen", got)
	}
	if err := f.store.Reader.QueryRowContext(ctx, "SELECT created_by FROM thread_flow_presets WHERE id=?", predecessorID).Scan(&owner); err != nil || owner != root.ID {
		t.Fatal("prior creator changed after edit", err)
	}
	if got := find(query, viewerToken, "feature-implementation"); !reflect.DeepEqual(got, local) {
		t.Fatal("Workspace override changed after cold reopen", got)
	}
	if got := find("?workspace_id="+other.ID, editorToken, "feature-implementation"); !reflect.DeepEqual(got, global) {
		t.Fatal("Workspace override leaked across Workspaces", got)
	}
	// Custom delete ignores a caller-supplied query Workspace and checks the stored one.
	deleted := jsonBody(t, request("DELETE", custom+"?workspace_id="+other.ID, editorToken, "", 200, nil))
	if !reflect.DeepEqual(deleted, map[string]any{"deleted": true, "reset_builtin": false}) || find(query, viewerToken, id) != nil {
		t.Fatal(deleted)
	}
	request("DELETE", custom, editorToken, "", 404, nil)
	reset := map[string]any{"deleted": true, "reset_builtin": true}
	for i := 0; i < 2; i++ {
		got := jsonBody(t, request("DELETE", builtin+query, editorToken, "", 200, nil))
		if !reflect.DeepEqual(got, reset) || !reflect.DeepEqual(find(query, viewerToken, global["id"].(string)), global) {
			t.Fatal("Workspace reset did not reveal global override", got)
		}
	}
	request("DELETE", builtin, editorToken, "", 403, nil)
	got := jsonBody(t, request("DELETE", builtin, rootToken, "", 200, nil))
	factory := find(query, viewerToken, "feature-implementation")
	if !reflect.DeepEqual(got, reset) || factory["name"] != "Feature Implementation" ||
		factory["created_at"] != "1970-01-01T00:00:00Z" || factory["updated_at"] != "1970-01-01T00:00:00Z" {
		t.Fatal("global reset did not restore exact factory", got, factory)
	}
	for _, action := range []struct{ method, path string }{
		{"POST", "/api/v1/workspaces/" + owned.ID + "/thread-flows/start"},
		{"POST", "/api/v1/thread-flows/fixture-run/control"},
	} {
		if response := call(t, f.app.handler, action.method, action.path, "{}", rootToken, nil); response.Code < 400 {
			t.Fatalf("deferred run route unexpectedly executed: %s %d", action.path, response.Code)
		}
	}
	var runCount int
	if err := f.store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM thread_flow_runs").Scan(&runCount); err != nil || runCount != 0 {
		t.Fatal("preset CRUD created a flow run", err, runCount)
	}
}
