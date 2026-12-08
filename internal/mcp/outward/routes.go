package outward

import (
	"fmt"
	"otto/internal/core"
	"otto/internal/mcp/valuejson"
	"otto/internal/orderedjson"
	"sort"
	"strings"
)

// SelfCall is the pure source endpoint binding. HasBody distinguishes absent
// payload from a JSON null payload. Execution still needs the caller's own
// short-lived credential and each target endpoint's native authorization.
type SelfCall struct {
	Method, Path string
	HasBody      bool
	Body         any
}
type routeBuilder struct {
	args any
	err  error
}

func (b *routeBuilder) required(key string) string {
	value, err := ArgString(b.args, key)
	if b.err == nil {
		b.err = err
	}
	return value
}
func (b *routeBuilder) integer(key string) int64 {
	value, err := ArgI64(b.args, key)
	if b.err == nil {
		b.err = err
	}
	return value
}
func (b *routeBuilder) text(key string) (string, bool) {
	value, ok := objectValue(b.args, key).(string)
	return value, ok
}
func (b *routeBuilder) value(key string) (any, bool) {
	return objectLookup(b.args, key)
}
func (b *routeBuilder) path(pattern string, keys ...string) string {
	values := make([]any, len(keys))
	for i, key := range keys {
		values[i] = Segment(b.required(key))
	}
	return fmt.Sprintf(pattern, values...)
}
func (b *routeBuilder) finish(method, path string, body any) (SelfCall, error) {
	if b.err != nil {
		return SelfCall{}, b.err
	}
	return SelfCall{Method: method, Path: path, HasBody: method != "GET" && method != "DELETE", Body: body}, nil
}
func (b *routeBuilder) copy(body map[string]any, keys ...string) {
	for _, key := range keys {
		if value, ok := b.value(key); ok {
			body[key] = cloneValue(value)
		}
	}
}
func (b *routeBuilder) strings(body map[string]any, nonempty bool, keys ...string) {
	for _, key := range keys {
		if value, ok := b.text(key); ok && (!nonempty || value != "") {
			body[key] = value
		}
	}
}
func (b *routeBuilder) optionalQuery(path string, pairs ...QueryPair) string {
	if query := OptQuery(b.args, pairs); query != "" {
		return path + "?" + query
	}
	return path
}
func unknownTool(tool string) error {
	return core.Error{Kind: core.Invalid, Detail: "unknown otto tool '" + tool + "'"}
}

func issueRoute(tool string, args any) (SelfCall, error) {
	b := routeBuilder{args: args}
	switch tool {
	case "search_issues":
		path := "/api/v1/issue/search?account_id=" + Segment(b.required("account_id"))
		if value, ok := b.text("query"); ok {
			path += "&q=" + Segment(value)
		}
		if value, ok := b.text("project"); ok && value != "" {
			path += "&project=" + Segment(value)
		}
		if value, ok := b.text("jql"); ok && strings.TrimSpace(value) != "" {
			path += "&jql=" + Segment(value)
		}
		filter := ""
		switch value := objectValue(args, "filter").(type) {
		case map[string]any, *orderedjson.Object:
			raw, err := valuejson.Marshal(value)
			if err == nil {
				filter = string(raw)
			}
		case string:
			if strings.TrimSpace(value) != "" {
				filter = value
			}
		}
		if filter != "" {
			path += "&filter=" + Segment(filter)
		}
		for _, key := range []string{"start_at", "limit"} {
			if number := U64Lenient(objectValue(args, key)); number != nil {
				path += fmt.Sprintf("&%s=%d", key, *number)
			}
		}
		return b.finish("GET", path, nil)
	case "list_issue_transitions":
		return b.finish("GET", b.path("/api/v1/issue/%s/%s/transitions", "account_id", "key"), nil)
	case "list_issue_projects":
		return b.finish("GET", b.path("/api/v1/issue/projects?account_id=%s&meta=1", "account_id"), nil)
	case "list_issue_types":
		return b.finish("GET", b.path("/api/v1/issue/%s/%s/issue-types", "account_id", "project_key"), nil)
	case "get_issue":
		return b.finish("GET", b.path("/api/v1/issue/%s/%s/full", "account_id", "key"), nil)
	case "comment_issue", "transition_issue":
		path := b.path("/api/v1/issue/%s/%s/", "account_id", "key")
		key, suffix := "body", "comment"
		if tool == "transition_issue" {
			key, suffix = "transition_id", "transitions"
		}
		return b.finish("POST", path+suffix, map[string]any{key: b.required(key)})
	case "create_issue":
		account := b.required("account_id")
		body := map[string]any{}
		for _, key := range []string{"project_key", "issue_type", "summary"} {
			body[key] = b.required(key)
		}
		for _, key := range []string{"description", "priority", "parent", "epic"} {
			if value, ok := b.text(key); ok && strings.TrimSpace(value) != "" {
				body[key] = value
			}
		}
		if labels, ok := objectValue(args, "labels").([]any); ok && len(labels) > 0 {
			body["labels"] = cloneValue(labels)
		}
		if fields := objectValue(args, "fields"); fields != nil {
			if object, ok := objectMap(fields); ok && len(object) > 0 {
				body["fields"] = cloneValue(fields)
			}
		}
		return b.finish("POST", "/api/v1/issue/"+Segment(account)+"/issues", body)
	default:
		return SelfCall{}, unknownTool(tool)
	}
}
func databaseRoute(args any, write bool) (SelfCall, error) {
	b := routeBuilder{args: args}
	connection, statement := b.required("connection_id"), b.required("statement")
	max := uint64(200)
	if number := U64Lenient(objectValue(args, "max_rows")); number != nil {
		max = *number
	}
	var node any
	if text, ok := b.text("node"); ok {
		node = text
	}
	body := map[string]any{"statement": statement, "max_rows": max, "node": node}
	suffix := "mcp-query"
	if write {
		if max < 1 {
			max = 1
		}
		if max > 200 {
			max = 200
		}
		body["max_rows"] = max
		body["mask"] = true
		body["timeout_ms"] = QueryDBTimeoutMS
		suffix = "query"
	}
	return b.finish("POST", "/api/v1/connections/"+Segment(connection)+"/db/"+suffix, body)
}

func RouteFor(tool string, args any) (SelfCall, error) {
	if strings.HasPrefix(tool, "aws_") || strings.HasPrefix(tool, "k8s_") {
		return consoleRoute(tool, args)
	}
	switch tool {
	case "search_confluence", "get_confluence_page", "list_confluence_page_comments", "create_confluence_page", "update_confluence_page", "comment_confluence_page":
		return confluenceRoute(tool, args)
	}
	if _, ok := simpleRoutes[tool]; ok {
		return miscRoute(tool, args)
	}
	switch tool {
	case "list_swarm_runs", "get_swarm_board", "post_swarm_board", "broadcast_message", "open_session", "send_message", "wait_session", "get_usage_summary", "list_improvement_edits", "run_goal_loop", "create_work_item", "room_post", "room_read", "assistant_remember", "assistant_forget", "assistant_recall", "create_scheduled_task", "update_scheduled_task", "set_scheduled_task_enabled":
		return miscRoute(tool, args)
	}
	if strings.HasPrefix(tool, "vault_") || strings.HasPrefix(tool, "design_") || tool == "list_design_projects" || tool == "list_memory" || tool == "search_memory" {
		return vaultDesignRoute(tool, args)
	}
	switch tool {
	case "open_pr_draft", "list_repos", "git_status", "list_prs", "list_pr_reviews", "get_pr_checks", "get_pr_diff", "merge_pr", "get_pr", "create_pr", "comment_pr", "start_pr_review":
		return gitRoute(tool, args)
	case "list_workflows", "get_workflow", "list_workflow_runs", "get_workflow_run", "run_workflow", "cancel_workflow_run", "list_broker_clusters", "list_broker_topics", "get_broker_topic", "list_consumer_groups", "consume_broker_messages", "produce_broker_message":
		return workflowBrokerRoute(tool, args)
	}
	b := routeBuilder{args: args}
	switch tool {
	case "query_db_readonly", "query_db":
		return databaseRoute(args, tool == "query_db")
	case "search_issues", "list_issue_transitions", "list_issue_projects", "list_issue_types", "get_issue", "comment_issue", "create_issue", "transition_issue":
		return issueRoute(tool, args)
	case "search_codebase":
		ws, query := b.required("workspace_id"), b.required("query")
		path := "/api/v1/workspaces/" + Segment(ws) + "/mcp/code-search?q=" + Segment(query)
		if value, ok := b.text("path"); ok {
			path += "&path=" + Segment(value)
		}
		if number := U64Lenient(objectValue(args, "max_results")); number != nil {
			path += fmt.Sprintf("&max=%d", *number)
		}
		return b.finish("GET", path, nil)
	case "get_context_packet":
		return b.finish("POST", b.path("/api/v1/workspaces/%s/mcp/context-packet", "workspace_id"), cloneValue(args))
	case "get_proof_pack":
		path := b.path("/api/v1/workspaces/%s/mcp/proof-pack?", "workspace_id")
		for _, key := range []string{"repo_id", "branch", "goal_loop_id"} {
			if value, ok := b.text(key); ok {
				path += key + "=" + Segment(value) + "&"
			}
		}
		return b.finish("GET", path, nil)
	case "list_connections":
		return b.finish("GET", b.path("/api/v1/workspaces/%s/connections", "workspace_id"), nil)
	case "api_list":
		return b.finish("GET", b.optionalQuery(b.path("/api/v1/workspaces/%s/api-client/overview", "workspace_id"), QueryPair{"q", "q"}, QueryPair{"collection_id", "collection_id"}, QueryPair{"kind", "kind"}), nil)
	case "api_get_request":
		return b.finish("GET", b.path("/api/v1/workspaces/%s/api-client/requests/%s?shape=agent", "workspace_id", "request_id"), nil)
	case "api_history":
		ws := b.required("workspace_id")
		path := "/api/v1/workspaces/" + Segment(ws) + "/api-client/history"
		if id, ok := b.text("id"); ok && id != "" {
			return b.finish("GET", path+"/"+Segment(id), nil)
		}
		if summary, ok := objectValue(args, "summary").(bool); ok && summary {
			path += "/summaries"
		}
		return b.finish("GET", b.optionalQuery(path, QueryPair{"limit", "limit"}, QueryPair{"q", "q"}, QueryPair{"status", "status"}, QueryPair{"request_id", "request_id"}, QueryPair{"source", "source"}), nil)
	case "api_execute":
		path := b.path("/api/v1/workspaces/%s/api-client/requests/%s/execute", "workspace_id", "request_id")
		rangeObject(objectValue(args, "vars"), func(key string, value any) bool {
			if text, ok := value.(string); ok && strings.Contains(text, "{{") && b.err == nil {
				b.err = core.Error{Kind: core.Invalid, Detail: "vars override '" + key + "' must not contain '{{' (no nested substitution)"}
			}
			return b.err == nil
		})
		body := map[string]any{"shape": "agent"}
		b.copy(body, "environment_id", "vars", "timeout_ms", "confirm", "confirm_new_host", "decode_jwt")
		return b.finish("POST", path, body)
	case "api_upsert_request":
		ws := b.required("workspace_id")
		body := map[string]any{}
		for _, key := range []string{"name", "method", "url"} {
			body[key] = b.required(key)
		}
		b.copy(body, "collection_id", "headers", "query", "body_mode", "body", "auth", "extras", "ssh_connection_id")
		path := "/api/v1/workspaces/" + Segment(ws) + "/api-client/requests"
		if id, ok := b.text("request_id"); ok && id != "" {
			return b.finish("PATCH", path+"/"+Segment(id), body)
		}
		return b.finish("POST", path, body)
	case "api_run_automation":
		return b.finish("POST", b.path("/api/v1/workspaces/%s/api-client/automations/%s/run", "workspace_id", "automation_id"), map[string]any{})
	default:
		return SelfCall{}, unknownTool(tool)
	}
}

func sortedKeys(object map[string]any) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func joinQuery(parts []string) string { return strings.Join(parts, "&") }
