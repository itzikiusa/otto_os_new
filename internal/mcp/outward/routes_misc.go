package outward

import (
	"fmt"
	"otto/internal/orderedjson"
	"strings"
)

type simpleRoute struct {
	method, path string
	keys         []string
}

var simpleRoutes = map[string]simpleRoute{
	"list_swarms":                 {"GET", "/api/v1/workspaces/%s/swarm/swarms", []string{"workspace_id"}},
	"get_swarm":                   {"GET", "/api/v1/swarm/swarms/%s", []string{"swarm_id"}},
	"list_swarm_projects":         {"GET", "/api/v1/swarm/swarms/%s/projects", []string{"swarm_id"}},
	"list_swarm_tasks":            {"GET", "/api/v1/swarm/projects/%s/tasks", []string{"project_id"}},
	"list_sessions":               {"GET", "/api/v1/workspaces/%s/sessions", []string{"workspace_id"}},
	"get_session":                 {"GET", "/api/v1/sessions/%s", []string{"session_id"}},
	"list_findings":               {"GET", "/api/v1/reviews/%s/findings", []string{"review_id"}},
	"get_finding":                 {"GET", "/api/v1/findings/%s", []string{"finding_id"}},
	"list_product_stories":        {"GET", "/api/v1/workspaces/%s/product/stories", []string{"workspace_id"}},
	"get_product_story":           {"GET", "/api/v1/product/stories/%s", []string{"story_id"}},
	"list_integrations":           {"GET", "/api/v1/workspaces/%s/integrations", []string{"workspace_id"}},
	"test_integration":            {"POST", "/api/v1/workspaces/%s/integrations/%s/test", []string{"workspace_id", "channel"}},
	"list_bundled_skills":         {"GET", "/api/v1/library/bundled", nil},
	"get_self_improvement_config": {"GET", "/api/v1/workspaces/%s/self-improvement", []string{"workspace_id"}},
	"list_improvement_runs":       {"GET", "/api/v1/workspaces/%s/improvement/runs", []string{"workspace_id"}},
	"get_improvement_run":         {"GET", "/api/v1/improvement/runs/%s", []string{"run_id"}},
	"run_self_improvement":        {"POST", "/api/v1/workspaces/%s/self-improvement/run", []string{"workspace_id"}},
	"approve_improvement_edit":    {"POST", "/api/v1/improvement/edits/%s/approve", []string{"edit_id"}},
	"reject_improvement_edit":     {"POST", "/api/v1/improvement/edits/%s/reject", []string{"edit_id"}},
	"rollback_improvement_edit":   {"POST", "/api/v1/improvement/edits/%s/rollback", []string{"edit_id"}},
	"list_scheduled_tasks":        {"GET", "/api/v1/workspaces/%s/scheduled-tasks", []string{"workspace_id"}},
	"get_scheduled_task":          {"GET", "/api/v1/scheduled-tasks/%s", []string{"task_id"}},
	"list_scheduled_task_runs":    {"GET", "/api/v1/scheduled-tasks/%s/runs", []string{"task_id"}},
	"run_scheduled_task":          {"POST", "/api/v1/scheduled-tasks/%s/run", []string{"task_id"}},
	"delete_scheduled_task":       {"DELETE", "/api/v1/scheduled-tasks/%s", []string{"task_id"}},
}

func miscRoute(tool string, args any) (SelfCall, error) {
	b := routeBuilder{args: args}
	if route, ok := simpleRoutes[tool]; ok {
		var body any
		if route.method == "POST" {
			body = map[string]any{}
		}
		return b.finish(route.method, b.path(route.path, route.keys...), body)
	}
	switch tool {
	case "list_swarm_runs":
		return b.finish("GET", b.optionalQuery(b.path("/api/v1/workspaces/%s/swarm/runs", "workspace_id"), QueryPair{"swarm_id", "swarm_id"}), nil)
	case "get_swarm_board":
		return b.finish("GET", b.optionalQuery(b.path("/api/v1/swarm/swarms/%s/board", "swarm_id"), QueryPair{"project_id", "project_id"}, QueryPair{"task_id", "task_id"}), nil)
	case "post_swarm_board":
		path := b.path("/api/v1/swarm/swarms/%s/board", "swarm_id")
		body := map[string]any{"body": b.required("body")}
		b.strings(body, false, "project_id", "task_id")
		return b.finish("POST", path, body)
	case "broadcast_message":
		path := b.path("/api/v1/workspaces/%s/broadcast", "workspace_id")
		return b.finish("POST", path, map[string]any{"text": b.required("text")})
	case "open_session":
		path := b.path("/api/v1/workspaces/%s/sessions/open", "workspace_id")
		body := orderedjson.New()
		body.Set("provider", b.required("provider"))
		for _, key := range []string{"title", "cwd", "model", "prompt"} {
			if value, ok := b.text(key); ok && value != "" {
				body.Set(key, value)
			}
		}
		return b.finish("POST", path, body)
	case "send_message":
		path := b.path("/api/v1/sessions/%s/message", "session_id")
		return b.finish("POST", path, map[string]any{"text": b.required("text")})
	case "wait_session":
		path := b.path("/api/v1/sessions/%s/wait?", "session_id") + OptQuery(args, []QueryPair{{"status", "status"}, {"timeout_secs", "timeout_secs"}})
		return b.finish("GET", path, nil)
	case "get_usage_summary":
		parts := []string{}
		if value := U64Lenient(objectValue(args, "days")); value != nil {
			parts = append(parts, fmt.Sprintf("days=%d", *value))
		}
		if value, ok := objectValue(args, "otto_only").(bool); ok {
			parts = append(parts, fmt.Sprintf("otto_only=%t", value))
		}
		path := "/api/v1/usage/summary"
		if len(parts) > 0 {
			path += "?" + strings.Join(parts, "&")
		}
		return b.finish("GET", path, nil)
	case "list_improvement_edits":
		return b.finish("GET", b.optionalQuery(b.path("/api/v1/workspaces/%s/improvement/edits", "workspace_id"), QueryPair{"status", "status"}), nil)
	case "run_goal_loop":
		path := b.path("/api/v1/workspaces/%s/goal-loops", "workspace_id")
		body := cloneValue(args)
		removeObject(body, "workspace_id")
		setObject(body, "autostart", true)
		return b.finish("POST", path, body)
	case "create_work_item":
		path := b.path("/api/v1/swarm/projects/%s/tasks", "project_id")
		body := orderedjson.New()
		body.Set("title", b.required("title"))
		body.Set("description", nil)
		body.Set("priority", nil)
		for _, key := range []string{"description", "priority"} {
			if value, ok := b.text(key); ok {
				body.Set(key, value)
			}
		}
		return b.finish("POST", path, body)
	case "room_post":
		path := b.path("/api/v1/agent-rooms/%s/messages", "room_id")
		body := orderedjson.New()
		body.Set("text", b.required("text"))
		if value, ok := b.text("session_id"); ok && value != "" {
			body.Set("session_id", value)
		}
		return b.finish("POST", path, body)
	case "room_read":
		path := b.path("/api/v1/agent-rooms/%s/messages?", "room_id")
		after, _ := b.text("after")
		before, _ := b.text("before")
		after, before = strings.TrimSpace(after), strings.TrimSpace(before)
		switch {
		case after != "":
			path += "after=" + Segment(after)
		case before != "":
			path += "before=" + Segment(before)
		default:
			path += "tail=true"
		}
		limit := int64(50)
		if value := I64Lenient(objectValue(args, "limit")); value != nil {
			limit = *value
		}
		path += fmt.Sprintf("&limit=%d", limit)
		if session, ok := b.text("session_id"); ok && session != "" {
			path += "&session_id=" + Segment(session)
		}
		return b.finish("GET", path, nil)
	case "assistant_remember", "assistant_forget", "assistant_recall":
		verb := strings.TrimPrefix(tool, "assistant_")
		body := orderedjson.New()
		for _, key := range []string{"text", "kind", "tags", "query", "k", "session_id"} {
			if value, ok := b.value(key); ok && value != nil {
				body.Set(key, cloneValue(value))
			}
		}
		if verb == "remember" {
			b.required("text")
		}
		if verb == "forget" {
			b.required("query")
		}
		return b.finish("POST", "/api/v1/assistant/agent/"+verb, body)
	case "create_scheduled_task":
		path := b.path("/api/v1/workspaces/%s/scheduled-tasks", "workspace_id")
		body := cloneValue(args)
		removeObject(body, "workspace_id")
		return b.finish("POST", path, body)
	case "update_scheduled_task":
		path := b.path("/api/v1/scheduled-tasks/%s", "task_id")
		body := cloneValue(args)
		removeObject(body, "task_id")
		removeObject(body, "workspace_id")
		return b.finish("PATCH", path, body)
	case "set_scheduled_task_enabled":
		path := b.path("/api/v1/scheduled-tasks/%s", "task_id")
		enabled := true
		if value, ok := objectValue(args, "enabled").(bool); ok {
			enabled = value
		}
		return b.finish("PATCH", path, map[string]any{"enabled": enabled})
	default:
		return SelfCall{}, unknownTool(tool)
	}
}
