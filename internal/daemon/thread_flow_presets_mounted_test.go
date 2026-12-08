package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/workspaces"
)

func TestIntegratedThreadFlowPresetsList(t *testing.T) {
	ctx := context.Background()
	f := integrated(t, nil)
	a, owner := seedAccount(t, f, "flow-preset-owner", true)
	v, viewer := seedAccount(t, f, "flow-preset-viewer", false)
	x, outsider := seedAccount(t, f, "flow-preset-outsider", false)
	m, noFeature := seedAccount(t, f, "flow-preset-no-feature", false)
	ws := workspaces.New(f.store)
	w, err := ws.Create(ctx, "Saved flows", t.TempDir(), a.ID)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := ws.Create(ctx, "Foreign flows", t.TempDir(), a.ID)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/thread-flows/presets"
	scoped := path + "?workspace_id=" + w.ID
	// This is the first request, before any new route/storage dependency.
	// The pinned Go206+3 executable returns 404 for this exact owned request.
	const wantFlowCount = 10
	factoryIDs := []string{"feature-implementation", "performance-optimization", "pr-review-readonly", "test-coverage", "bug-hunt-fix",
		"refactor-migration", "security-audit", "review-fix-loop", "architecture-docs", "release-readiness"}
	get := func(path, token string, want int, configure func(*http.Request)) []map[string]any {
		t.Helper()
		response := call(t, f.app.handler, "GET", path, "", token, configure)
		status(t, response, want)
		if want != http.StatusOK {
			return nil
		}
		var body struct {
			Presets []map[string]any `json:"presets"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Presets == nil {
			t.Fatalf("invalid preset response: %s (%v)", response.Body.String(), err)
		}
		return body.Presets
	}
	before := get(scoped, owner, http.StatusOK, nil)
	if len(before) != wantFlowCount {
		t.Fatalf("want %d factories, got %d", wantFlowCount, len(before))
	}
	var savedRows int
	if err := f.store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM thread_flow_presets").Scan(&savedRows); err != nil || savedRows != 0 {
		t.Fatal("GET wrote factory rows", err, savedRows)
	}

	for i, row := range before {
		cfg := row["config"].(map[string]any)
		if row["id"] != factoryIDs[i] || row["created_at"] != "1970-01-01T00:00:00Z" ||
			row["updated_at"] != "1970-01-01T00:00:00Z" || row["workspace_id"] != nil ||
			row["builtin"] != true || cfg["default_step_budget_secs"] != float64(0) || len(cfg["steps"].([]any)) == 0 {
			t.Fatal(row)
		}
		if _, exists := row["created_by"]; exists {
			t.Fatal("internal ownership field on wire")
		}
	}
	if before[2]["config"].(map[string]any)["read_only"] != true ||
		before[1]["config"].(map[string]any)["capture_before_after"] != true ||
		before[7]["config"].(map[string]any)["review_fix_iterations"] != float64(3) {
		t.Fatal("factory config drift")
	}

	for _, id := range []string{v.ID, x.ID} {
		if err := f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.View}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{v.ID, m.ID} {
		if err := ws.SetMember(ctx, w.ID, id, workspaces.Viewer); err != nil {
			t.Fatal(err)
		}
	}
	// Fixture entries use the table and stored JSON written by the predecessor.
	// The inherited 600-second factory cap is projected only on a wholly
	// unmodified cap, and stores still retain the original config bytes.
	saved := `{"steps":[{"key":"log","title":"Review","kind":"plan","enabled":true,"skippable":true,"delegate_to_ai":false,"multi_model":false,"budget_secs":600,"description":"existing custom step"}],"default_step_budget_secs":600,"instructions":"retained"}`
	deliberate := `{"steps":[{"key":"log","title":"Review","kind":"plan","enabled":true,"skippable":true,"delegate_to_ai":false,"multi_model":false,"budget_secs":53,"description":"other workspace"}],"default_step_budget_secs":600}`
	seed := func(id string, scope any, name string, builtin int, config string) {
		t.Helper()
		if _, err := f.store.Writer.ExecContext(ctx, `INSERT INTO thread_flow_presets(id,workspace_id,name,description,category,icon,shortcut,builtin,config_json,created_by,created_at,updated_at)
			VALUES(?,?,?,'saved','custom','split',NULL,?,?,?,'2026-12-05T00:00:00Z','2026-12-06T00:00:00+00:00')`,
			id, scope, name, builtin, config, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	seed("feature-implementation", nil, "Global edited factory", 1, saved)
	seed("feature-implementation@"+w.ID, w.ID, "Own Workspace override", 1, saved)
	seed("feature-implementation@"+foreign.ID, foreign.ID, "Foreign Workspace override", 1, deliberate)
	seed("z-global", nil, "Saved global", 0, saved)
	seed("a-workspace", w.ID, "Saved local", 0, saved)
	seed("private-foreign", foreign.ID, "Saved foreign", 0, "{}")
	global := get(path, viewer, http.StatusOK, nil)
	local := get(scoped, viewer, http.StatusOK, nil)
	other := get(path+"?workspace_id="+foreign.ID, owner, http.StatusOK, nil)
	if len(global) != 11 || global[0]["name"] != "Global edited factory" || global[10]["id"] != "z-global" {
		t.Fatal("global preset merge is incorrect")
	}
	if len(local) != 12 || local[0]["id"] != "feature-implementation" || local[0]["name"] != "Own Workspace override" ||
		local[0]["workspace_id"] != w.ID || local[10]["id"] != "a-workspace" || local[11]["id"] != "z-global" {
		t.Fatal("workspace preset merge/order is incorrect")
	}
	factoryConfig := local[0]["config"].(map[string]any)
	customConfig := local[10]["config"].(map[string]any)
	foreignConfig := other[0]["config"].(map[string]any)
	if factoryConfig["instructions"] != "retained" || factoryConfig["default_step_budget_secs"] != float64(0) ||
		factoryConfig["steps"].([]any)[0].(map[string]any)["budget_secs"] != float64(0) ||
		customConfig["default_step_budget_secs"] != float64(600) ||
		foreignConfig["default_step_budget_secs"] != float64(600) ||
		foreignConfig["steps"].([]any)[0].(map[string]any)["budget_secs"] != float64(53) {
		t.Fatal("stored config, deliberate cap, or factory cap changed")
	}
	var stored string
	if err := f.store.Reader.QueryRowContext(ctx, "SELECT config_json FROM thread_flow_presets WHERE id=?", "feature-implementation@"+w.ID).Scan(&stored); err != nil || stored != saved {
		t.Fatal("listing mutated the saved override", err)
	}

	get(scoped, "", http.StatusUnauthorized, nil)
	get(scoped, noFeature, http.StatusForbidden, nil)
	get(scoped, outsider, http.StatusForbidden, nil)
	get(path+"?workspace_id="+foreign.ID, viewer, http.StatusForbidden, nil)
	get(path+"?workspace_id=scratch", viewer, http.StatusForbidden, nil)
	get(scoped+"&workspace_id="+foreign.ID, owner, http.StatusBadRequest, nil)
	pinned := func(r *http.Request) {
		actor := auth.Context{EffectiveUser: v, MCPScope: &auth.MCPScope{WorkspaceID: &w.ID}}
		*r = *r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, actor))
	}
	if got := get(path, viewer, http.StatusOK, pinned); !reflect.DeepEqual(got, local) {
		t.Fatal("pinned context did not select its Workspace")
	}
	get(path+"?workspace_id="+foreign.ID, viewer, http.StatusForbidden, pinned)
	shared := func(r *http.Request) {
		actor := auth.Context{EffectiveUser: a, Scope: &auth.SessionScope{}}
		*r = *r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, actor))
	}
	get(path, owner, http.StatusForbidden, shared)
	get(scoped, owner, http.StatusForbidden, shared)
	status(t, call(t, f.app.handler, "HEAD", scoped, "", viewer, nil), http.StatusOK)
	for _, route := range []struct{ method, path string }{
		{"POST", "/api/v1/workspaces/" + w.ID + "/thread-flows/start"},
		{"POST", "/api/v1/thread-flows/fixture-run/control"},
	} {
		if response := call(t, f.app.handler, route.method, route.path, "{}", owner, nil); response.Code < 400 {
			t.Fatalf("unfinished action %s %s returned HTTP %d", route.method, route.path, response.Code)
		}
	}
}
