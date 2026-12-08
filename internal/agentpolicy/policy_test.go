package agentpolicy

import (
	"encoding/json"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/valuejson"
	"otto/internal/orderedjson"
	"reflect"
	"strings"
	"testing"
)

func value(t *testing.T, text string) any {
	t.Helper()
	v, err := valuejson.Decode([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func rule(text string) Rule { return Rule{ID: "r", Text: text, Enforce: DeriveEnforcement(text)} }
func TestSourceReadOnlyCatalogAndExtraSends(t *testing.T) {
	for _, spec := range outward.ToolSpecs() {
		bare := strings.TrimPrefix(spec["name"].(string), "otto.")
		if outward.ToolIsMutating(bare) {
			if got := Decide(true, nil, bare, map[string]any{}); got.Kind != Deny {
				t.Fatal("mutating tool permitted", bare, got)
			}
		}
	}
	for _, bare := range []string{"room_post", "ask_human_approval", "assistant_remember", "assistant_forget", "create_pr", "merge_pr", "comment_issue", "send_message", "k8s_action"} {
		if got := Decide(true, nil, bare, map[string]any{}); got.Kind != Deny {
			t.Fatal(bare, got)
		}
	}
	for _, bare := range []string{"list_prs", "get_pr", "search_issues", "vault_read", "room_read", "k8s_logs"} {
		if got := Decide(true, nil, bare, map[string]any{}); got.Kind != Pass {
			t.Fatal(bare, got)
		}
	}
	if got := Decide(true, []Rule{rule("Ask before touching prod")}, "create_pr", value(t, `{"title":"prod fix"}`)); got.Kind != Deny {
		t.Fatal(got)
	}
	for _, bare := range []string{"create_pr", "room_post"} {
		if got := Decide(false, nil, bare, map[string]any{}); got.Kind != Pass {
			t.Fatal("directed caller governance changed", got)
		}
	}
}
func TestSourceSensitiveActionsAndPaginationExceptions(t *testing.T) {
	for _, tc := range []struct{ tool, args string }{
		{"test_integration", `{"channel":"slack"}`}, {"create_scheduled_task", `{"destination":{"type":"slack","channel":"C1"}}`}, {"api_upsert_request", `{"headers":{"api_key":"synthetic"}}`}, {"vault_write", `{"visibility":"public"}`}, {"api_execute", `{"url":"https://api.example.test/users/42/password"}`}, {"api_execute", `{"url":"/repos/o/r/collaborators/bob"}`},
	} {
		if got := Decide(false, nil, tc.tool, value(t, tc.args)); got.Kind != ForceApproval || got.Risk != "sensitive" {
			t.Fatal(tc, got)
		}
	}
	for _, tc := range []struct{ tool, args string }{
		{"create_scheduled_task", `{"destination":{"type":"none"}}`}, {"list_prs", `{"page_token":"abc","password":"synthetic"}`}, {"comment_pr", `{"body":"lgtm","next_token":"t"}`}, {"comment_pr", `{"body":"fixes the password reset bug"}`},
		// Source recognizes only lowercase URL/path prefixes before ASCII folding.
		{"api_execute", `{"url":"HTTPS://api.example.test/users/password"}`},
	} {
		if got := Decide(false, nil, tc.tool, value(t, tc.args)); got.Kind != Pass {
			t.Fatal(tc, got)
		}
	}
}
func TestSourceRuleDerivationAndDecisionPrecedence(t *testing.T) {
	got := DeriveEnforcement("Ask before touching prod")
	if got == nil || got.Kind != "approval" || !reflect.DeepEqual(got.Terms, []string{"prod"}) {
		t.Fatal(got)
	}
	got = DeriveEnforcement("Never post in #general or Slack")
	if got == nil || got.Kind != "deny" || !strings.Contains(strings.Join(got.Terms, " "), "#general") || !strings.Contains(strings.Join(got.Terms, " "), "slack") {
		t.Fatal(got)
	}
	got = DeriveEnforcement(`Get my approval before changing "billing-api"`)
	if got == nil || !reflect.DeepEqual(got.Terms, []string{"billing-api", "billing"}) {
		t.Fatal(got)
	}
	for _, text := range []string{"Be concise and friendly", "Ask before doing anything weird"} {
		if DeriveEnforcement(text) != nil {
			t.Fatal("prompt-only rule promoted", text)
		}
	}
	rules := []Rule{rule("Ask before touching production")}
	if got := Decide(false, rules, "k8s_action", value(t, `{"cluster":"prod-eu","verb":"scale"}`)); got.Kind != ForceApproval || got.Risk != "agent_rule" {
		t.Fatal(got)
	}
	for _, tc := range []struct{ tool, args string }{{"k8s_action", `{"cluster":"staging"}`}, {"comment_issue", `{"body":"cannot reproduce"}`}, {"k8s_logs", `{"cluster":"prod"}`}} {
		if got := Decide(false, rules, tc.tool, value(t, tc.args)); got.Kind != Pass {
			t.Fatal(tc, got)
		}
	}
	rules = append(rules, rule("Never merge to prod"))
	if got := Decide(false, rules, "merge_pr", value(t, `{"repo_id":"prod-api","api_key":"synthetic"}`)); got.Kind != Deny {
		t.Fatal("deny did not outrank approval/sensitivity", got)
	}
}
func TestSourceReadOnlyHTTPRouteTemplates(t *testing.T) {
	for _, tc := range [][2]string{{"GET", "/api/v1/workspaces/{wid}/sessions"}, {"HEAD", "/anything"}, {"OPTIONS", "/anything"}, {"POST", "/api/v1/mcp/otto-tools/invoke"}, {"POST", "/api/v1/workspaces/{wid}/vault/vaults/{vid}/search"}, {"POST", "/api/v1/connections/{id}/db/mcp-query"}} {
		if !ReadOnlyRouteAllowed(tc[0], tc[1]) {
			t.Fatal(tc)
		}
	}
	for _, tc := range [][2]string{{"POST", "/api/v1/agent-rooms/{id}/messages"}, {"POST", "/api/v1/repos/{id}/prs/{n}/comments"}, {"POST", "/api/v1/workspaces/{wid}/canvas/scenes"}, {"PUT", "/api/v1/workspaces/{wid}/vault/vaults/{vid}/notes"}, {"DELETE", "/api/v1/sessions/{id}"}, {"POST", "/api/v1/workspaces/{wid}/browser/login"}, {"POST", "/api/v1/k8s/clusters/{id}/actions"}, {"PATCH", "/api/v1/personal-agents/{id}"}} {
		if ReadOnlyRouteAllowed(tc[0], tc[1]) {
			t.Fatal(tc)
		}
	}
	// The actual helper classifies all non-read methods by template; a target's
	// router independently rejects unsupported methods.
	if !ReadOnlyRouteAllowed("PATCH", "/api/v1/mcp/http") {
		t.Fatal("invented method-specific tightening")
	}
	if ReadOnlyRouteAllowed("POST", "/api/v1/connections/concrete-id/db/mcp-query") {
		t.Fatal("concrete path confused with trusted template")
	}
	for _, text := range []string{`{"read_only":"true"}`, `{}`, `null`} {
		if MetaIsReadOnly(value(t, text)) {
			t.Fatal(text)
		}
	}
	if !MetaIsReadOnly(value(t, `{"read_only":true}`)) {
		t.Fatal("flag lost")
	}
}
func TestSourceReadOnlyAllowlistCoversEveryNonMutatingPostTool(t *testing.T) {
	checked := 0
	for _, spec := range outward.ToolSpecs() {
		bare := strings.TrimPrefix(spec["name"].(string), "otto.")
		if ReadOnlyDenies(bare) || bare == "assistant_recall" {
			continue
		}
		schema := spec["inputSchema"].(*orderedjson.Object)
		propsValue, _ := schema.Get("properties")
		props, _ := propsValue.(*orderedjson.Object)
		requiredValue, _ := schema.Get("required")
		required, _ := requiredValue.([]any)
		args := map[string]any{}
		for _, field := range required {
			key := field.(string)
			propertyValue, _ := props.Get(key)
			property, _ := propertyValue.(*orderedjson.Object)
			enumValue, _ := property.Get("enum")
			var sample any = "zzsample"
			if enum, ok := enumValue.([]any); ok && len(enum) > 0 {
				sample = enum[0]
			} else {
				propertyType, _ := property.Get("type")
				switch propertyType {
				case "integer", "number":
					sample = json.Number("7")
				case "boolean":
					sample = true
				case "array":
					sample = []any{}
				case "object":
					sample = map[string]any{}
				}
			}
			args[key] = sample
		}
		call, err := outward.RouteFor(bare, args)
		if err != nil || call.Method == "GET" {
			continue
		}
		checked++
		path, _, _ := strings.Cut(call.Path, "?")
		parts := strings.Split(path, "/")
		for i, part := range parts {
			if part == "zzsample" || part == "7" {
				parts[i] = "{v}"
			}
		}
		if !ReadOnlyRouteAllowed("POST", strings.Join(parts, "/")) {
			t.Error("non-mutating call blocked by route policy", bare, call.Path)
		}
	}
	if checked < 3 {
		t.Fatal("catalog read POST walk incomplete", checked)
	}
}
