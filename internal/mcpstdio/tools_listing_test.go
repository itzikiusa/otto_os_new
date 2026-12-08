package mcpstdio

import (
	"strings"
	"testing"
)

func TestToolsListingSourceNativeScopesAndGovernedExclusion(t *testing.T) {
	for _, tc := range []struct {
		source           *string
		assistant, cloud bool
		count            int
	}{{nil, false, true, 103}, {ptrString("assistant"), true, true, 111}, {ptrString("review"), false, false, 0}, {ptrString("vault-docs-review"), false, false, 8}} {
		tools, err := toolsSourceCatalog(tc.source)
		if err != nil {
			t.Fatal(err)
		}
		if tc.count > 0 && len(tools) != tc.count {
			t.Fatalf("source %v count%d", tc.source, len(tools))
		}
		assistant, cloud := false, false
		for _, tool := range tools {
			name := serverString(tool, "name")
			assistant = assistant || strings.HasPrefix(name, "assistant_")
			cloud = cloud || strings.HasPrefix(name, "aws_")
		}
		if assistant != tc.assistant || cloud != tc.cloud {
			t.Fatal("source listing scope changed")
		}
	}
	// Accepted governance delta: native and legacy collisions no longer hide
	// enabled canonical capabilities. Scope checks above are unchanged.
	for _, name := range []string{"unknown"} {
		spec, err := toolsGovernedSpec(name)
		if err != nil || spec != nil {
			t.Fatalf("native/alias unexpectedly proxied %s", name)
		}
	}
	for _, name := range []string{"otto_get_pr", "otto_get_usage_summary", "otto_design_list", "otto_aws_sqs_send", "otto_assistant_remember", "otto_create_pr", "otto_ui_state"} {
		spec, err := toolsGovernedSpec(name)
		if err != nil || spec == nil || spec["name"] != "otto."+strings.TrimPrefix(name, "otto_") {
			t.Fatal("governed proxy unavailable")
		}
	}
	legacy, err := toolsNativeGovernedSpec("otto_git_pr_review")
	if err != nil || legacy == nil || legacy["name"] != "otto.list_pr_reviews" {
		t.Fatal("legacy PR capability lost canonical authority")
	}

}
func TestToolsListingSourceUIStubAndNamesOnly(t *testing.T) {
	names := []string{"otto.create_pr", "otto.ui_state", "otto.ui_navigate", "otto.get_pr", "otto.get_usage_summary"}
	for _, granted := range []bool{false, true} {
		tools, err := toolsGovernedListing(names, granted)
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]bool{}
		for _, tool := range tools {
			name := serverString(tool, "name")
			if found[name] {
				t.Fatalf("duplicate canonical projection %s", name)
			}
			found[name] = true
		}
		if !found["otto_create_pr"] || !found["otto_get_pr"] || !found["otto_get_usage_summary"] || found["otto_ui_request_control"] == granted || found["otto_ui_state"] != granted {
			t.Fatalf("UI/native duplication source listing %v", found)
		}
	}
}
func TestToolsListingSessionProfileSanitizesButDoesNotValidateOrCap(t *testing.T) {
	if toolsEnabledPath(nil) != "/mcp/otto-server/enabled" {
		t.Fatal("none path changed")
	}
	for _, tc := range []struct{ raw, want string }{{"bad$/é, ok_1- , ", "bad,ok_1-"}, {" ,é$ ", ""}, {strings.Repeat("x,", 20), strings.TrimSuffix(strings.Repeat("x,", 20), ",")}} {
		if got := toolsEnabledPath(&tc.raw); got != "/mcp/otto-server/enabled?profiles="+tc.want {
			t.Fatal(got)
		}
	}
	// The session parses a received filter even when no profile was requested;
	// that differs deliberately from the standalone external server's hook.
	filter := toolsParseFilter(toolsValue(t, `{"profile":{"ids":["p"],"label":"Reads","profiles":[{"id":"p","name":"Reads","include_tools":["otto_get_pr"]}]}}`))
	if filter == nil || !filter.Allows("otto_get_pr") || filter.Allows("otto_create_pr") {
		t.Fatal("source filter not parsed")
	}

}
