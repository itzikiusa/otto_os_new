package activityruntime

import (
	"encoding/json"
	"fmt"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/orderedjson"
	"otto/internal/textutil"
	"strings"
)

type trailDraft struct {
	Source    activitymodel.TrailSource
	Kind      activitymodel.TrailKind
	Level     activitymodel.TrailLevel
	Summary   string
	Detail    any
	HasDetail bool
}
type taskOp struct {
	ExtID  string
	Title  *string
	Status *activitymodel.TaskStatus
}
type normalizedActivity struct {
	Trail  *trailDraft
	Tasks  *[]activityrepo.NewTask
	TaskOp *taskOp
}

func activityField(v any, k string) (any, bool) {
	if o, ok := v.(*orderedjson.Object); ok {
		return o.Get(k)
	}
	if o, ok := v.(map[string]any); ok {
		v, ok := o[k]
		return v, ok
	}
	return nil, false
}
func activityGet(v any, k string) any       { x, _ := activityField(v, k); return x }
func activityString(v any, k string) string { s, _ := activityGet(v, k).(string); return s }
func activityClip(s string, n int) string   { return textutil.ClipChars(strings.TrimSpace(s), n) }
func toolFailed(v any) bool {
	flagged := func(v any) bool {
		bad, _ := activityGet(v, "is_error").(bool)
		success, ok := activityGet(v, "success").(bool)
		return bad || (ok && !success)
	}
	return flagged(v) || flagged(activityGet(v, "tool_response"))
}
func normalizeCodex(p any) *trailDraft {
	kind := activityString(p, "type")
	if kind == "" {
		return nil
	}
	d := &trailDraft{Source: activitymodel.TrailSourceAgent, Kind: activitymodel.TrailKindOther, Level: activitymodel.TrailLevelInfo, Summary: activityClip(kind, 80)}
	if kind == "agent-turn-complete" {
		d.Kind = activitymodel.TrailKindSession
		d.Summary = "Agent finished responding"
	}
	return d
}
func normalizeClaude(p any) normalizedActivity {
	var out normalizedActivity
	draft := func(source activitymodel.TrailSource, kind activitymodel.TrailKind, level activitymodel.TrailLevel, s string) {
		out.Trail = &trailDraft{Source: source, Kind: kind, Level: level, Summary: s}
	}
	switch activityString(p, "hook_event_name") {
	case "UserPromptSubmit":
		prompt := activityString(p, "prompt")
		if strings.TrimSpace(prompt) != "" {
			draft(activitymodel.TrailSourceUser, activitymodel.TrailKindPrompt, activitymodel.TrailLevelInfo, activityClip(prompt, 240))
		}
	case "SessionStart":
		msg := "Session started"
		switch activityString(p, "source") {
		case "resume":
			msg = "Session resumed"
		case "compact":
			msg = "Context compacted"
		case "clear":
			msg = "Conversation cleared"
		}
		draft(activitymodel.TrailSourceAgent, activitymodel.TrailKindSession, activitymodel.TrailLevelInfo, msg)
	case "Stop":
		draft(activitymodel.TrailSourceAgent, activitymodel.TrailKindSession, activitymodel.TrailLevelInfo, "Agent finished responding")
	case "Notification":
		msg, ok := activityGet(p, "message").(string)
		if !ok {
			msg = "Notification"
		}
		draft(activitymodel.TrailSourceAgent, activitymodel.TrailKindOther, activitymodel.TrailLevelWarn, activityClip(msg, 200))
	case "PostToolUse":
		input, has := activityField(p, "tool_input")
		normalizeActivityTool(activityString(p, "tool_name"), input, has, activityGet(p, "tool_response"), toolFailed(p), &out)
	}
	return out
}
func normalizeActivityTool(tool string, input any, hasInput bool, response any, failed bool, out *normalizedActivity) {
	s := func(k string) string { return activityString(input, k) }
	draft := func(kind activitymodel.TrailKind, summary string, detail bool) {
		level := activitymodel.TrailLevelInfo
		if failed {
			level = activitymodel.TrailLevelError
		}
		out.Trail = &trailDraft{Source: activitymodel.TrailSourceAgent, Kind: kind, Level: level, Summary: summary, HasDetail: detail && hasInput}
		if detail && hasInput {
			out.Trail.Detail = orderedjson.Clone(input)
		}
	}
	title := func(s string) *string {
		if strings.TrimSpace(s) == "" {
			return nil
		}
		return &s
	}
	switch tool {
	case "TodoWrite":
		if todos, ok := activityGet(input, "todos").([]any); ok {
			tasks := make([]activityrepo.NewTask, 0, len(todos))
			for _, t := range todos {
				name, ok := activityGet(t, "content").(string)
				if !ok {
					name, ok = activityGet(t, "activeForm").(string)
				}
				if !ok {
					name = "(task)"
				}
				status, ok := activitymodel.ParseTaskStatus(activityString(t, "status"))
				if !ok {
					status = activitymodel.TaskStatusPending
				}
				tasks = append(tasks, activityrepo.NewTask{Title: name, Status: status})
			}
			out.Tasks = &tasks
		}
	case "TaskCreate":
		v := activityGet(activityGet(response, "task"), "id")
		var id string
		ok := false
		switch n := v.(type) {
		case string:
			id = n
			ok = true
		case json.Number, float64:
			b, e := orderedjson.Marshal(n)
			if e == nil {
				id = string(b)
				ok = true
			}
		}
		if ok {
			pending := activitymodel.TaskStatusPending
			out.TaskOp = &taskOp{ExtID: id, Title: title(s("subject")), Status: &pending}
		}
	case "TaskUpdate":
		id := s("taskId")
		if id != "" {
			var status *activitymodel.TaskStatus
			if value, ok := activitymodel.ParseTaskStatus(s("status")); ok {
				status = &value
			}
			out.TaskOp = &taskOp{ExtID: id, Title: title(s("subject")), Status: status}
		}
	case "Bash":
		cmd := s("command")
		if strings.TrimSpace(cmd) != "" {
			draft(activitymodel.TrailKindCommand, "$ "+activityClip(cmd, 200), true)
		}
	case "Skill":
		name := s("command")
		if name == "" {
			name = s("skill")
		}
		draft(activitymodel.TrailKindSkill, "Loaded skill: "+activityClip(name, 80), false)
	case "Task":
		desc := s("description")
		if desc == "" {
			desc = s("subagent_type")
		}
		draft(activitymodel.TrailKindTool, "Task: "+activityClip(desc, 120), false)
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		path := s("file_path")
		label := tool
		if path != "" {
			i := strings.LastIndexAny(path, "/\\")
			label = tool + ": " + path[i+1:]
		}
		draft(activitymodel.TrailKindFile, label, true)
	case "WebFetch", "WebSearch":
		what := s("url")
		if what == "" {
			what = s("query")
		}
		draft(activitymodel.TrailKindWeb, tool+": "+activityClip(what, 120), false)
	case "Read", "Glob", "Grep", "LS", "NotebookRead", "":
	default:
		draft(activitymodel.TrailKindTool, activityClip(tool, 80), true)
	}
}
func allTasksDone(tasks []activitymodel.AgentTask) bool {
	if len(tasks) == 0 {
		return false
	}
	for _, t := range tasks {
		if t.Status != activitymodel.TaskStatusCompleted {
			return false
		}
	}
	return true
}
func taskTransitionSummary(prior, now []activitymodel.AgentTask) *string {
	done, active := map[string]bool{}, map[string]bool{}
	for _, t := range prior {
		if t.Status == activitymodel.TaskStatusCompleted {
			done[t.Title] = true
		}
		if t.Status == activitymodel.TaskStatusInProgress {
			active[t.Title] = true
		}
	}
	newDone, newActive := []string{}, []string{}
	for _, t := range now {
		if t.Status == activitymodel.TaskStatusCompleted && !done[t.Title] {
			newDone = append(newDone, t.Title)
		}
		if t.Status == activitymodel.TaskStatusInProgress && !active[t.Title] {
			newActive = append(newActive, t.Title)
		}
	}
	var summary string
	switch {
	case len(newDone) == 1:
		summary = "✓ Completed: " + activityClip(newDone[0], 120)
	case len(newDone) > 1:
		summary = fmt.Sprintf("✓ Completed %d tasks", len(newDone))
	case len(newActive) == 1:
		summary = "▶ Started: " + activityClip(newActive[0], 120)
	case len(newActive) > 1:
		summary = fmt.Sprintf("▶ Started %d tasks", len(newActive))
	case len(prior) == 0 && len(now) > 0:
		suffix := "s"
		if len(now) == 1 {
			suffix = ""
		}
		summary = fmt.Sprintf("Planned %d task%s", len(now), suffix)
	default:
		return nil
	}
	return &summary
}
