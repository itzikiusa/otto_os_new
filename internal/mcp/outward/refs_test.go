package outward

import (
	"encoding/json"
	"otto/internal/auth"
	"otto/internal/mcp/valuejson"
	"reflect"
	"strings"
	"testing"
)

func sourceJSON(t *testing.T, text string) any {
	t.Helper()
	value, err := valuejson.Decode([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return value
}
func TestSourcePinVerdictDeniesUnverifiableAndScopeFirst(t *testing.T) {
	ws := "ws-a"
	pin := auth.MCPScope{AllowWrites: true, WorkspaceID: &ws}
	if reason := PinVerdict(pin, "run_workflow", map[string]any{"workspace_id": ws}); reason != nil {
		t.Fatal(*reason)
	}
	if reason := PinVerdict(pin, "run_workflow", map[string]any{"workspace_id": "ws-b"}); reason == nil || !strings.Contains(*reason, "scoped to workspace 'ws-a'") {
		t.Fatal(reason)
	}
	for _, tool := range PinUnverifiable() {
		for _, args := range []any{map[string]any{}, map[string]any{"workspace_id": ws}} {
			if reason := PinVerdict(pin, tool, args); reason == nil {
				t.Fatal("pin echo passed", tool)
			}
		}
	}
	for _, tool := range []string{"k8s_top", "list_workflows", "ui_open"} {
		if reason := PinVerdict(pin, tool, map[string]any{}); reason != nil {
			t.Fatal(tool, *reason)
		}
	}
	if reason := PinVerdict(auth.UnrestrictedMCPScope(), "get_finding", map[string]any{}); reason != nil {
		t.Fatal(*reason)
	}
	pin.AllowWrites = false
	if reason := PinVerdict(pin, "merge_pr", map[string]any{}); reason == nil || !strings.Contains(*reason, "read-only") {
		t.Fatal(reason)
	}
}
func TestSourcePRAliasesNormalizeBeforeHashing(t *testing.T) {
	for _, tc := range []struct{ tool, in, want string }{
		{"get_pr", `{"repo_id":"r","pr_number":"52"}`, `{"repo_id":"r","number":52}`},
		{"start_pr_review", `{"number":7}`, `{"pr_number":7}`},
		{"merge_pr", `{"number":" +9223372036854775807 ","pr_number":2}`, `{"number":9223372036854775807}`},
	} {
		got := NormalizeArgs(tc.tool, sourceJSON(t, tc.in))
		if !reflect.DeepEqual(got, sourceJSON(t, tc.want)) {
			t.Fatal(tc.tool, got)
		}
	}
	for _, tc := range []struct{ tool, in string }{{"comment_pr", `{"number":3,"body":"x"}`}, {"list_workflows", `{"number":3}`}, {"get_pr", `{"number":3.0}`}, {"get_pr", `{"number":null,"pr_number":7}`}, {"get_pr", `{"number":"9223372036854775808"}`}} {
		if got := NormalizeArgs(tc.tool, sourceJSON(t, tc.in)); got != nil {
			t.Fatal("unexpected normalization", tc, got)
		}
	}
}
func TestSourceConfluenceAndTransitionResolution(t *testing.T) {
	for _, tc := range [][2]string{{"12345", "12345"}, {"https://x.atlassian.net/wiki/spaces/ST/pages/98765/My+Page", "98765"}, {"https://x/wiki/pages/viewpage.action?pageId=4242", "4242"}, {"/pages/12?pageId=34", "34"}} {
		got := ConfluencePageID(tc[0])
		if got == nil || *got != tc[1] {
			t.Fatal(tc, got)
		}
	}
	if ConfluencePageID("My Page") != nil {
		t.Fatal("title accepted as id")
	}
	list := sourceJSON(t, `[{"id":"11","name":"Start progress","to_status":"In Progress"},{"id":21,"name":"Done","to_status":"Done"}]`)
	for _, wanted := range []string{"in progress", "Start Progress"} {
		id, err := MatchTransition(list, wanted)
		if err != nil || id != "11" {
			t.Fatal(id, err)
		}
	}
	if _, err := MatchTransition(list, "Reopen"); err == nil || !strings.Contains(err.Error(), "21  Done → Done") {
		t.Fatal(err)
	}
	// Despite the source doc comment mentioning id, this pure helper only
	// matches name then target status; numeric ids are resolved by its caller.
	if _, err := MatchTransition(list, "21"); err == nil {
		t.Fatal("invented id matching")
	}
	ambiguous := []any{map[string]any{"id": json.Number("1"), "name": "same"}, map[string]any{"id": "2", "name": "SAME"}}
	if _, err := MatchTransition(ambiguous, "same"); err == nil || !strings.Contains(err.Error(), "matches 2 transitions") {
		t.Fatal(err)
	}
}
func TestSourceVaultWorkspaceSelectionLeavesRBACToRoute(t *testing.T) {
	rows := []WorkspaceMembership{{ID: "view-only", Role: auth.Viewer}, {ID: "editable", Role: auth.Editor}}
	if got := PickVaultWorkspace(rows, false); got == nil || *got != "view-only" {
		t.Fatal(got)
	}
	if got := PickVaultWorkspace(rows, true); got == nil || *got != "editable" {
		t.Fatal(got)
	}
	if got := PickVaultWorkspace(rows[:1], true); got == nil || *got != "view-only" {
		t.Fatal(got)
	}
	if PickVaultWorkspace(nil, false) != nil {
		t.Fatal("empty membership resolved")
	}
}
