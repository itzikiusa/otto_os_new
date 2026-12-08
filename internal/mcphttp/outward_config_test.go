package mcphttp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/mcp"
	"otto/internal/mcp/outward"
	"otto/internal/mcprepo"
	"otto/internal/mcpstdio"
	"otto/internal/orderedjson"
	"otto/internal/settings"
	"strings"
	"testing"
)

func responseObject(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	return v
}
func TestOutwardConfigSourceValidationAndPartialWrites(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	ctx := context.Background()
	repo := settings.New(f.store)
	patch := func(body string) *httptest.ResponseRecorder {
		return f.send(t, f.tokens["root"], "PATCH", "/api/v1/mcp/otto-server", body, "application/json")
	}
	w := patch(`{"enabled":true,"tools":["unknown"]}`)
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	raw, err := repo.Get(ctx, "mcp_otto_server_enabled")
	if err != nil || string(raw) != "true" {
		t.Fatal("source partial enabled write lost", string(raw), err)
	}
	w = patch(`{"enabled":false,"approval_exempt_tools":["unknown"]}`)
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	raw, err = repo.Get(ctx, "mcp_otto_server_enabled")
	if err != nil || string(raw) != "true" {
		t.Fatal("invalid exemption wrote config", string(raw), err)
	}
	w = patch(`{"tools":["otto.create_pr","create_pr","broadcast_message"]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	raw, err = repo.Get(ctx, "mcp_otto_server_tools")
	if err != nil || string(raw) != `["create_pr","create_pr","broadcast_message"]` {
		t.Fatal("source normalization/duplicates changed", string(raw), err)
	}
	known, err := repo.Get(ctx, "mcp_otto_server_ui_tools_known")
	if err != nil || len(known) < 3 {
		t.Fatal("known UI tools missing", err)
	}
	w = patch(`{"tools":[" create_pr "]}`)
	if w.Code != 400 {
		t.Fatal("source tools unexpectedly trimmed", w.Code, w.Body.String())
	}
	w = patch(`{"approval_exempt_tools":["merge_pr"]}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "second explicit toggle") {
		t.Fatal(w.Code, w.Body.String())
	}
	// Existing scoped rules of disabled tools are removed; category survives.
	aa := mcprepo.NewAutoApprove(f.store)
	ws := "ws"
	for _, n := range []mcp.NewAutoApproveRule{{Name: "global", Enabled: true, Scope: "global", TargetKind: "tool", Target: "create_pr", CreatedBy: "root"}, {Name: "scoped", Enabled: true, Scope: "workspace", WorkspaceID: &ws, TargetKind: "tool", Target: "create_pr", CreatedBy: "root"}, {Name: "category", Enabled: true, Scope: "global", TargetKind: "category", Target: "Git", CreatedBy: "root"}} {
		if _, err := aa.Create(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	w = patch(`{"tools":["broadcast_message"]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	rules, err := aa.List(ctx)
	if err != nil || len(rules) != 1 || rules[0].TargetKind != "category" {
		t.Fatal("source per-tool stale pruning changed", rules, err)
	}
	// Source writes use SettingsRepo invalidation, so the next call sees them.
	w = patch(`{"tools":["broadcast_message"],"approval_exempt_tools":["broadcast_message"]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	args, _ := orderedjson.Decode([]byte(`{"workspace_id":"ws","text":"synthetic"}`))
	a, err := f.authority.Authenticate(ctx, f.tokens["root"])
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.runtime.Invoke(ctx, a, "broadcast_message", args, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	executed, _ := result.(*orderedjson.Object).Get("executed")
	if executed != true {
		t.Fatal("actual auto-rule did not reach native HTTP", result)
	}
}
func TestOutwardStatusEnabledCatalogAndSourceMasterIndependence(t *testing.T) {
	t.Parallel()
	f := newOutwardFixtureNoNetwork(t)
	ctx := context.Background()
	for k, v := range map[string]string{"mcp_otto_server_tools": `["query_db_readonly","create_pr","list_workflows"]`, "mcp_otto_server_enabled": "false"} {
		if err := settings.New(f.store).Put(ctx, k, []byte(v)); err != nil {
			t.Fatal(err)
		}
	}
	status := f.send(t, f.tokens["root"], "GET", "/api/v1/mcp/otto-server", "", "")
	if status.Code != 200 {
		t.Fatal(status.Code, status.Body.String())
	}
	object := responseObject(t, status)
	tools := object["tools"].([]any)
	if len(tools) != len(outward.ToolSpecs()) || object["enabled"] != false || object["has_token"] != false || object["require_approval_dangerous"] != true {
		t.Fatal("status source defaults/catalog shape changed")
	}
	want := []string{}
	for _, tool := range tools {
		o := tool.(map[string]any)
		if o["enabled"] == true {
			want = append(want, o["name"].(string))
		}
		if _, ok := o["auto_approved_by"].([]any); !ok {
			t.Fatal("source rule badges shape")
		}
	}
	light := f.send(t, f.tokens["root"], "GET", "/api/v1/mcp/otto-server/enabled?profiles=database", "", "")
	if light.Code != 200 {
		t.Fatal(light.Code, light.Body.String())
	}
	got := responseObject(t, light)
	raw, _ := json.Marshal(got["enabled"])
	expected, _ := json.Marshal(want)
	if string(raw) != string(expected) || got["outward_enabled"] != false || got["ui_granted"] != false {
		t.Fatal("light names diverged from status", light.Body.String())
	}
	// Profile travels separately; enabled names themselves remain globally on.
	if !strings.Contains(light.Body.String(), "otto.create_pr") || got["profile"].(map[string]any)["label"] != "Database" {
		t.Fatal(light.Body.String())
	}
	token, _, err := f.authority.IssueMCPTokenWithScope(ctx, "viewer", nil, auth.MCPScope{Tools: &[]string{}, AllowWrites: false})
	if err != nil {
		t.Fatal(err)
	}
	w := f.send(t, token, "GET", "/api/v1/mcp/otto-server/enabled", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "otto.create_pr") {
		t.Fatal("light source read incorrectly scope-filtered", w.Code, w.Body.String())
	}
	scoped := f.send(t, token, "POST", "/api/v1/mcp/http?profile=full",
		`{"jsonrpc":"2.0","id":"scope-check","method":"tools/list"}`, "application/json")
	if scoped.Code != http.StatusOK || !strings.Contains(scoped.Body.String(), `"tools":[]`) {
		t.Fatal("the authenticated outward list did not enforce the empty token scope", scoped.Code)
	}
	viewer := f.tokens["viewer"]
	viewerLight := f.send(t, viewer, "GET", "/api/v1/mcp/otto-server/enabled", "", "")
	viewerRPC := f.send(t, viewer, "POST", "/api/v1/mcp/http",
		`{"jsonrpc":"2.0","id":"viewer-check","method":"tools/list"}`, "application/json")
	if viewerLight.Code != http.StatusOK || viewerRPC.Code != http.StatusForbidden {
		t.Fatal("ordinary viewer authority changed", viewerLight.Code, viewerRPC.Code)
	}

	// The same bridge connection lists with a restricted token, then loses its
	// authority on the next request after revocation in the mounted handler.
	allowed := []string{"query_db_readonly", "create_pr"}
	restricted, info, err := f.authority.IssueMCPTokenWithScope(ctx, "editor", nil, auth.MCPScope{Tools: &allowed, AllowWrites: false})
	if err != nil {
		t.Fatal(err)
	}
	var codes []int
	transport := outwardFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/api/v1/mcp/http?profile=full" {
			t.Fatalf("stdio used unexpected host path %s %s", r.Method, r.URL.RequestURI())
		}
		if len(codes) == 1 {
			revoked := f.send(t, f.tokens["root"], "DELETE", "/api/v1/mcp/tokens/"+info.ID, "", "")
			if revoked.Code != http.StatusNoContent {
				t.Fatalf("mounted revocation returned %d", revoked.Code)
			}
		}
		recorder := httptest.NewRecorder()
		f.handler.ServeHTTP(recorder, r)
		codes = append(codes, recorder.Code)
		return recorder.Result(), nil
	})
	var stdout, stderr bytes.Buffer
	options := mcpstdio.Options{
		Args: []string{"--profile=full"}, Version: "fixture-version", Stderr: &stderr,
		LookupEnv: func(key string) (string, bool) {
			switch key {
			case "OTTO_API_TOKEN":
				return restricted, true
			case "OTTO_MCP_BASE":
				return "http://fixture.invalid", true
			}
			return "", false
		},
		ReadFile:     func(string) ([]byte, error) { t.Fatal("stdio read unexpected file"); return nil, nil },
		FallbackBase: func() (string, error) { t.Fatal("stdio used unexpected host fallback"); return "", nil },
		HTTPClient: func(context.Context) (*http.Client, func(), error) {
			return &http.Client{Transport: transport}, func() {}, nil
		},
	}
	input := strings.NewReader(`{"id":1,"method":"tools/list"}` + "\n" + `{"id":2,"method":"tools/list"}` + "\n")
	if err := mcpstdio.RunServer(ctx, input, &stdout, options); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	const empty = `{"jsonrpc":"2.0","id":2,"result":{"tools":[]}}`
	if len(codes) != 2 || codes[0] != http.StatusOK || codes[1] != http.StatusUnauthorized || len(lines) != 2 || lines[1] != empty {
		t.Fatalf("mounted stdio listing and revocation changed: statuses %v", codes)
	}
	var advertised struct {
		ID     int `json:"id"`
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &advertised); err != nil || advertised.ID != 1 ||
		len(advertised.Result.Tools) != 1 || advertised.Result.Tools[0].Name != "otto.query_db_readonly" {
		t.Fatal("scoped stdio advertised tools outside the authenticated read-only list")
	}
}

func TestOutwardConfigTokenRotationAndExistingIrreversibleToggle(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	ctx := context.Background()
	old := []string{}
	for i := 0; i < 2; i++ {
		token, err := f.authority.IssueMCPToken(ctx, "root", outPtr(auth.LegacyOttoMCPServerLabel))
		if err != nil {
			t.Fatal(err)
		}
		old = append(old, token)
		if _, err = f.authority.Authenticate(ctx, token); err != nil {
			t.Fatal(err)
		}
	}
	scoped, _, err := f.authority.IssueMCPTokenWithScope(ctx, "root", outPtr("ci-preserved"), auth.MCPScope{AllowWrites: false, Tools: &[]string{"list_repos"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.authority.Authenticate(ctx, scoped); err != nil {
		t.Fatal(err)
	}
	other, err := f.authority.IssueMCPToken(ctx, "editor", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.authority.Authenticate(ctx, other); err != nil {
		t.Fatal(err)
	}
	w := f.send(t, f.tokens["root"], "PATCH", "/api/v1/mcp/otto-server", `{"rotate_token":true}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	result := responseObject(t, w)
	fresh, ok := result["token"].(string)
	if !ok || result["has_token"] != true {
		t.Fatal("one-time rotated token missing")
	}
	for _, token := range old {
		if _, err = f.authority.Authenticate(ctx, token); err == nil {
			t.Fatal("config rotation left owner token cached")
		}
	}
	if _, err = f.authority.Authenticate(ctx, scoped); err != nil {
		t.Fatal("legacy rotation revoked same-owner scoped token", err)
	}
	if _, err = f.authority.Authenticate(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	if _, err = f.authority.Authenticate(ctx, other); err != nil {
		t.Fatal("config rotation revoked another owner", err)
	}
	w = f.send(t, f.tokens["root"], "GET", "/api/v1/mcp/otto-server", "", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), fresh) {
		t.Fatal("status repeats plaintext token")
	}
	if _, err := mcprepo.NewAutoApprove(f.store).Create(ctx, mcp.NewAutoApproveRule{Name: "acknowledged merge", Enabled: true, Scope: "global", TargetKind: "tool", Target: "merge_pr", AllowIrreversible: true, CreatedBy: "root"}); err != nil {
		t.Fatal(err)
	}
	w = f.send(t, f.tokens["root"], "PATCH", "/api/v1/mcp/otto-server", `{"tools":["merge_pr"],"approval_exempt_tools":["merge_pr"]}`, "application/json")
	if w.Code != 200 {
		t.Fatal("source shim must preserve acknowledged irreversible toggle", w.Code, w.Body.String())
	}
	found := false
	for _, tool := range responseObject(t, w)["tools"].([]any) {
		v := tool.(map[string]any)
		if v["name"] == "otto.merge_pr" {
			found = true
			if v["approval_exempt"] != true || v["irreversible"] != true || len(v["auto_approved_by"].([]any)) != 1 {
				t.Fatal(v)
			}
		}
	}
	if !found {
		t.Fatal("merge catalog entry missing")
	}
}
