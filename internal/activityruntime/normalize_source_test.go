package activityruntime

import (
	"otto/internal/activitymodel"
	"otto/internal/orderedjson"
	"testing"
)

func normalizerValue(t *testing.T, raw string) any {
	t.Helper()
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func normalizerPredicate(t *testing.T, line int, ok bool) {
	t.Helper()
	if !ok {
		t.Fatalf("activity.rs:%d originalpredicate", line)
	}
}
func TestSourceActivityNormalizers(t *testing.T) {
	t.Run("task_create_and_update_become_upserts", func(t *testing.T) {
		n := normalizeClaude(normalizerValue(t, `{"hook_event_name":"PostToolUse","tool_name":"TaskCreate","tool_input":{"subject":"Make it generic"},"tool_response":{"task":{"id":"1","subject":"Make it generic"}}}`))
		if n.TaskOp == nil {
			t.Fatal("taskop")
		}
		op := n.TaskOp
		normalizerPredicate(t, 1085, op.ExtID == "1")
		normalizerPredicate(t, 1086, op.Title != nil && *op.Title == "Make it generic")
		normalizerPredicate(t, 1087, op.Status != nil && *op.Status == activitymodel.TaskStatusPending)
		normalizerPredicate(t, 1088, n.Tasks == nil && n.Trail == nil)
		n = normalizeClaude(normalizerValue(t, `{"hook_event_name":"PostToolUse","tool_name":"TaskUpdate","tool_input":{"taskId":"1","status":"completed"},"tool_response":{"success":true,"taskId":"1","statusChange":{"from":"in_progress","to":"completed"}}}`))
		if n.TaskOp == nil {
			t.Fatal("taskop")
		}
		op = n.TaskOp
		normalizerPredicate(t, 1097, op.ExtID == "1")
		normalizerPredicate(t, 1098, op.Status != nil && *op.Status == activitymodel.TaskStatusCompleted)
		normalizerPredicate(t, 1099, op.Title == nil)
		n = normalizeClaude(normalizerValue(t, `{"hook_event_name":"PostToolUse","tool_name":"TaskCreate","tool_input":{"subject":"x"}}`))
		normalizerPredicate(t, 1102, n.TaskOp == nil)
	})
	t.Run("user_prompt_becomes_user_trail", func(t *testing.T) {
		n := normalizeClaude(normalizerValue(t, `{"hook_event_name":"UserPromptSubmit","prompt":"build the thing"}`))
		if n.Trail == nil {
			t.Fatal("trail")
		}
		d := n.Trail
		normalizerPredicate(t, 1110, d.Source == activitymodel.TrailSourceUser)
		normalizerPredicate(t, 1111, d.Kind == activitymodel.TrailKindPrompt)
		normalizerPredicate(t, 1112, d.Summary == "build the thing")
		normalizerPredicate(t, 1113, n.Tasks == nil)
	})
	t.Run("bash_tool_becomes_command_trail", func(t *testing.T) {
		n := normalizeClaude(normalizerValue(t, `{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"cargo build"}}`))
		if n.Trail == nil {
			t.Fatal("trail")
		}
		d := n.Trail
		normalizerPredicate(t, 1124, d.Kind == activitymodel.TrailKindCommand)
		normalizerPredicate(t, 1125, d.Level == activitymodel.TrailLevelInfo)
		normalizerPredicate(t, 1126, d.Summary == "$ cargo build")
		normalizerPredicate(t, 1127, d.HasDetail)
	})
	t.Run("failed_tool_is_error_level", func(t *testing.T) {
		n := normalizeClaude(normalizerValue(t, `{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"exit 1"},"tool_response":{"is_error":true}}`))
		if n.Trail == nil {
			t.Fatal("trail")
		}
		normalizerPredicate(t, 1139, n.Trail.Level == activitymodel.TrailLevelError)
	})
	t.Run("skill_tool_becomes_skill_trail", func(t *testing.T) {
		n := normalizeClaude(normalizerValue(t, `{"hook_event_name":"PostToolUse","tool_name":"Skill","tool_input":{"command":"brainstorming"}}`))
		if n.Trail == nil {
			t.Fatal("trail")
		}
		normalizerPredicate(t, 1150, n.Trail.Kind == activitymodel.TrailKindSkill)
		normalizerPredicate(t, 1151, n.Trail.Summary == "Loaded skill: brainstorming")
	})
	t.Run("todowrite_syncs_tasks_without_trail", func(t *testing.T) {
		n := normalizeClaude(normalizerValue(t, `{"hook_event_name":"PostToolUse","tool_name":"TodoWrite","tool_input":{"todos":[{"content":"design","status":"completed","activeForm":"designing"},{"content":"build","status":"in_progress","activeForm":"building"}]}}`))
		if n.Tasks == nil {
			t.Fatal("tasks")
		}
		tasks := *n.Tasks
		normalizerPredicate(t, 1166, len(tasks) == 2)
		normalizerPredicate(t, 1167, tasks[0].Status == activitymodel.TaskStatusCompleted)
		normalizerPredicate(t, 1168, n.Trail == nil)
	})
	t.Run("read_tool_is_filtered_out", func(t *testing.T) {
		n := normalizeClaude(normalizerValue(t, `{"hook_event_name":"PostToolUse","tool_name":"Read","tool_input":{"file_path":"/tmp/x"}}`))
		normalizerPredicate(t, 1182, n.Trail == nil)
		normalizerPredicate(t, 1183, n.Tasks == nil)
	})
	t.Run("mcp_tool_falls_through_to_generic", func(t *testing.T) {
		n := normalizeClaude(normalizerValue(t, `{"hook_event_name":"PostToolUse","tool_name":"mcp__slack__send","tool_input":{}}`))
		if n.Trail == nil {
			t.Fatal("trail")
		}
		normalizerPredicate(t, 1194, n.Trail.Kind == activitymodel.TrailKindTool)
		normalizerPredicate(t, 1195, n.Trail.Summary == "mcp__slack__send")
	})
	t.Run("transition_detects_completion_start_and_plan", func(t *testing.T) {
		task := func(title string, s activitymodel.TaskStatus) activitymodel.AgentTask {
			return activitymodel.AgentTask{Title: title, Status: s}
		}
		now := []activitymodel.AgentTask{task("a", activitymodel.TaskStatusPending), task("b", activitymodel.TaskStatusPending)}
		s := taskTransitionSummary(nil, now)
		normalizerPredicate(t, 1204, s != nil && *s == "Planned 2 tasks")
		prior := []activitymodel.AgentTask{task("a", activitymodel.TaskStatusPending)}
		now = []activitymodel.AgentTask{task("a", activitymodel.TaskStatusInProgress)}
		s = taskTransitionSummary(prior, now)
		normalizerPredicate(t, 1211, s != nil && *s == "▶ Started: a")
		prior = []activitymodel.AgentTask{task("a", activitymodel.TaskStatusInProgress)}
		now = []activitymodel.AgentTask{task("a", activitymodel.TaskStatusCompleted)}
		s = taskTransitionSummary(prior, now)
		normalizerPredicate(t, 1218, s != nil && *s == "✓ Completed: a")
		prior = []activitymodel.AgentTask{task("a", activitymodel.TaskStatusCompleted)}
		now = []activitymodel.AgentTask{task("a", activitymodel.TaskStatusCompleted), task("b", activitymodel.TaskStatusPending)}
		normalizerPredicate(t, 1228, taskTransitionSummary(prior, now) == nil)
	})
	t.Run("all_done_requires_nonempty_and_all_completed", func(t *testing.T) {
		normalizerPredicate(t, 1233, !allTasksDone(nil))
		normalizerPredicate(t, 1234, !allTasksDone([]activitymodel.AgentTask{{Title: "a", Status: activitymodel.TaskStatusPending}}))
		normalizerPredicate(t, 1235, allTasksDone([]activitymodel.AgentTask{{Title: "a", Status: activitymodel.TaskStatusCompleted}}))
	})
	t.Run("codex_turn_complete_maps_to_session_trail", func(t *testing.T) {
		d := normalizeCodex(normalizerValue(t, `{"type":"agent-turn-complete"}`))
		if d == nil {
			t.Fatal("trail")
		}
		normalizerPredicate(t, 1241, d.Kind == activitymodel.TrailKindSession)
		normalizerPredicate(t, 1242, d.Summary == "Agent finished responding")
		normalizerPredicate(t, 1243, normalizeCodex(normalizerValue(t, `{}`)) == nil)
	})
}
