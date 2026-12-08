package ottoserver

import (
	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
	"testing"
)

func args(value map[string]any) *orderedjson.Object {
	v := orderedjson.New()
	for k, x := range value {
		v.Set(k, x)
	}
	return v
}

// Source mcp_outward.rs: plain_ids_from_an_unpinned_caller_need_no_lookup,
// a_gated_bare_id_call_learns_the_objects_workspace and
// workspace_rules_skip_unverifiable_and_library_tools. No endpoint is called.
func TestSourceReferenceLookupPolicy(t *testing.T) {
	id := "01KZTKNK3Z8N6VD9Q0MTDQSJ3V"
	for _, test := range []struct {
		tool                 string
		args                 map[string]any
		pinned, forced, want bool
	}{
		{"get_workflow", map[string]any{"workflow_id": id}, false, false, false},
		{"get_workflow", map[string]any{"workflow_id": "Nightly"}, false, false, true},
		{"get_workflow", map[string]any{"workflow_id": id}, true, false, true},
		{"k8s_top", map[string]any{"cluster_id": id}, true, false, false},
		{"search_issues", map[string]any{"query": "x"}, false, false, true},
		{"list_sessions", map[string]any{"workspace_id": "Casino"}, false, false, true},
		{"transition_issue", map[string]any{"account_id": id, "key": "K-1", "transition_id": "Done"}, false, false, true},
		{"get_session", map[string]any{"session_id": id}, true, false, true},
		{"get_session", map[string]any{"session_id": id}, false, false, false},
		{"send_message", map[string]any{"session_id": id}, false, false, true},
		{"get_session", map[string]any{"session_id": id}, false, true, true},
		{"get_scheduled_task", map[string]any{"task_id": id}, false, false, false},
	} {
		if got := refsNeedLookup(test.tool, args(test.args), test.pinned, test.forced); got != test.want {
			t.Fatalf("%s pinned%v forced%v: got%v", test.tool, test.pinned, test.forced, got)
		}
	}
	for _, probe := range outward.PinProbes() {
		if !refsNeedLookup(probe.Tool, args(map[string]any{probe.Argument: id, "workspace_id": "ws-pin"}), true, false) {
			t.Fatal("pin echo bypass", probe.Tool)
		}
	}
	for _, test := range [][2]string{{"run_workflow", "workflow_id"}, {"run_scheduled_task", "task_id"}, {"update_scheduled_task", "task_id"}, {"delete_scheduled_task", "task_id"}, {"post_swarm_board", "swarm_id"}} {
		if !outward.ToolIsDangerous(test[0]) || !refsNeedLookup(test[0], args(map[string]any{test[1]: id}), false, false) {
			t.Fatal("gated ID did not learn actual object workspace", test[0])
		}
	}
}
func TestSourceWorkspaceAutoRulesClassification(t *testing.T) {
	for _, tool := range []string{"approve_improvement_edit", "rollback_improvement_edit", "create_work_item", "assistant_forget", "vault_write", "vault_delete", "vault_rename", "k8s_action"} {
		if !workspaceRulesNeverApply(tool) {
			t.Fatal("workspace rule reached global/unverifiable/library target", tool)
		}
	}
	for _, tool := range []string{"run_workflow", "run_scheduled_task", "send_message", "create_pr"} {
		if workspaceRulesNeverApply(tool) {
			t.Fatal("source workspace rule unexpectedly removed", tool)
		}
	}
}
