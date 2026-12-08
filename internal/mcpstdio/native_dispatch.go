package mcpstdio

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
)

func toolsMetadataContains(key, name string) (bool, error) {
	rows, err := routingRows(key)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if text, ok := row.(string); ok && text == name {
			return true, nil
		}
		if tuple, ok := row.([]any); ok && len(tuple) > 0 && tuple[0] == name {
			return true, nil
		}
	}
	return false, nil
}
func toolsRunNative(ctx context.Context, h *toolsHTTP, name string, args any) (any, *int64, error) {
	repo, err := toolsMetadataContains("repo_tools", name)
	if err != nil {
		return nil, nil, err
	}
	if repo {
		resolved, err := toolsResolveRepoArg(ctx, h, args)
		if err != nil {
			return nil, nil, err
		}
		args = resolved
	}
	resolved, err := toolsResolveNativeRefs(ctx, h, name, args)
	if err != nil {
		return nil, nil, err
	}
	if resolved != nil {
		args = resolved
	}
	e := func(key string, value any) orderedjson.Entry { return orderedjson.Entry{Key: key, Value: value} }
	finish := func(value any, err error) (any, *int64, error) {
		if err != nil {
			return nil, nil, err
		}
		out, rows := toolsFinalize(value)
		return out, rows, nil
	}
	request := func(method, path string, body any) (any, error) {
		return h.json(ctx, method, path, body, toolsCallTimeout)
	}
	switch name {
	case "otto_api_list", "otto_api_get_request", "otto_api_history", "otto_api_execute", "otto_api_upsert_request", "otto_api_run_automation":
		return toolsRunAPI(ctx, h, name, args)
	case "otto_list_connections", "otto_db_schema", "otto_db_children", "otto_db_object", "otto_db_query", "otto_git_pr_review", "otto_product_story":
		return toolsRunData(ctx, h, name, args)
	case "canvas_list_scenes", "canvas_get_scene", "canvas_create_scene", "canvas_update_scene", "workbench_get", "workbench_list", "workbench_write":
		return toolsRunCanvas(ctx, h, name, args)
	case "browser_navigate", "browser_page", "browser_query", "browser_summarize", "browser_marks", "browser_login":
		return toolsRunBrowser(ctx, h, name, args)
	case "swarm_create_task":
		project, err := toolsArgString(args, "project_id")
		if err != nil {
			return nil, nil, err
		}
		title, err := toolsArgString(args, "title")
		if err != nil {
			return nil, nil, err
		}
		body := serverObject(e("title", title))
		for _, key := range []string{"description", "assignee_agent_id", "priority"} {
			if value := serverString(args, key); value != "" {
				body.Set(key, value)
			}
		}
		task, err := request(http.MethodPost, "/swarm/projects/"+outward.Segment(project)+"/tasks", body)
		return finish(serverObject(e("ok", true), e("task", task)), err)
	case "swarm_update_task":
		id, err := toolsArgString(args, "task_id")
		if err != nil {
			return nil, nil, err
		}
		body := orderedjson.New()
		for _, key := range []string{"status", "assignee_agent_id", "priority", "title", "description"} {
			if value := serverString(args, key); value != "" {
				body.Set(key, value)
			}
		}
		if body.Len() == 0 {
			return nil, nil, fmt.Errorf("nothing to update — pass at least one of status/assignee_agent_id/priority/title/description")
		}
		task, err := request(http.MethodPatch, "/swarm/tasks/"+outward.Segment(id), body)
		return finish(serverObject(e("ok", true), e("task", task)), err)
	case "swarm_run_task", "swarm_stop_run":
		key, kind, action := "task_id", "tasks", "run"
		if name == "swarm_stop_run" {
			key, kind, action = "run_id", "runs", "stop"
		}
		id, err := toolsArgString(args, key)
		if err != nil {
			return nil, nil, err
		}
		run, err := request(http.MethodPost, "/swarm/"+kind+"/"+outward.Segment(id)+"/"+action, orderedjson.New())
		return finish(serverObject(e("ok", true), e("run", run)), err)
	case "k8s_logs":
		path, err := toolsK8sLogsPath(args)
		if err != nil {
			return nil, nil, err
		}
		text, truncated, err := h.text(ctx, path)
		if err != nil {
			return nil, nil, err
		}
		lines := int64(strings.Count(text, "\n"))
		if text != "" && !strings.HasSuffix(text, "\n") {
			lines++
		}
		out, _ := toolsFinalize(serverObject(e("text", text), e("truncated", truncated)))
		return out, &lines, nil
	case "aws_sqs_peek":
		call, err := toolsReadRoute(name, args, nil)
		if err != nil {
			return nil, nil, err
		}
		return finish(request(http.MethodPost, call.path, call.body))
	case "aws_athena_query":
		account, err := toolsArgString(args, "account_id")
		if err != nil {
			return nil, nil, err
		}
		sql, err := toolsArgString(args, "sql")
		if err != nil {
			return nil, nil, err
		}
		body := serverObject(e("sql", sql))
		for _, key := range []string{"database", "workgroup", "output_location"} {
			value, err := toolsOptionalString(args, key)
			if err != nil {
				return nil, nil, err
			}
			if value != nil && *value != "" {
				body.Set(key, *value)
			}
		}
		return finish(request(http.MethodPost, "/aws/accounts/"+outward.Segment(account)+"/athena/query?"+strings.TrimLeft(toolsOptQuery(args, [][2]string{{"region", "region"}}), "&"), body))
	case "aws_sqs_send", "k8s_action", "k8s_pod_http":
		keys := []string{"account_id", "url", "body"}
		budget := 30 * time.Second
		if name == "k8s_action" {
			keys = []string{"cluster_id", "action", "kind", "namespace", "name"}
			budget = 75 * time.Second
		}
		if name == "k8s_pod_http" {
			keys = []string{"cluster_id", "namespace", "method", "path"}
			budget = 90 * time.Second
		}
		for _, key := range keys {
			if _, err := toolsArgString(args, key); err != nil {
				return nil, nil, err
			}
		}
		if name == "k8s_pod_http" && outward.U64Lenient(serverValue(args, "port")) == nil {
			return nil, nil, fmt.Errorf("missing argument 'port'")
		}
		return finish(toolsGovernedNativeWrite(ctx, h, name, args, budget))
	}
	assistant, err := routingRows("assistant_routes")
	if err != nil {
		return nil, nil, err
	}
	for _, row := range assistant {
		tuple := row.([]any)
		if tuple[0] == name {
			body, ok := orderedjson.Clone(args).(*orderedjson.Object)
			if !ok {
				body = orderedjson.New()
			}
			if h.creds.sessionID != nil {
				body.Set("session_id", *h.creds.sessionID)
			}
			return finish(request(http.MethodPost, "/assistant/agent/"+tuple[1].(string), body))
		}
	}
	read, err := toolsMetadataContains("feature_reads", name)
	if err != nil {
		return nil, nil, err
	}
	if !read {
		twin, err := toolsTwinRoute(name, args, h.creds.workspaceID, h.creds.sessionID)
		if err != nil {
			return nil, nil, err
		}
		if twin != nil {
			return toolsExecuteTwin(ctx, h, args, twin)
		}
	}
	directories, err := routingRows("directories")
	if err != nil {
		return nil, nil, err
	}
	for _, row := range directories {
		tuple := row.([]any)
		if tuple[0] == name {
			return finish(request(http.MethodGet, toolsDirectoryPath(tuple[1].(string), args, h.creds.workspaceID), nil))
		}
	}
	if read {
		workspace := h.creds.workspaceID
		if value := serverString(args, "workspace_id"); value != "" {
			workspace = &value
		}
		call, err := toolsReadRoute(name, args, workspace)
		if err != nil {
			return nil, nil, err
		}
		method := http.MethodGet
		if call.post {
			method = http.MethodPost
		}
		return finish(h.json(ctx, method, call.path, call.body, call.budget))
	}
	return nil, nil, fmt.Errorf("unknown tool `%s`", name)
}
func toolsExecuteTwin(ctx context.Context, h *toolsHTTP, args any, call *toolsTwinCall) (any, *int64, error) {
	body := call.body
	if body == nil {
		body = orderedjson.New()
	}
	var raw any
	var err error
	if call.method == http.MethodDelete {
		err = h.delete(ctx, call.path)
	} else {
		raw, err = h.json(ctx, call.method, call.path, body, toolsCallTimeout)
	}
	if err != nil {
		return nil, nil, err
	}
	return toolsTwinResult(args, call, raw)
}
func toolsTwinResult(args any, call *toolsTwinCall, raw any) (any, *int64, error) {
	out := orderedjson.New()
	var value any
	switch call.reply.kind {
	case "Raw":
		value = raw
	case "Wrap":
		out.Set(call.reply.key, raw)
		value = out
	case "OkWith":
		out.Set("ok", true)
		out.Set(call.reply.key, raw)
		value = out
	case "Trashed":
		out.Set("ok", true)
		out.Set("trashed", orderedjson.Clone(serverValue(args, "path")))
		value = out
	default:
		return nil, nil, fmt.Errorf("invalid source twin reply")
	}
	value, rows := toolsFinalize(value)
	return value, rows, nil
}
func toolsK8sLogsPath(args any) (string, error) {
	values := make([]string, 3)
	for i, key := range []string{"cluster_id", "namespace", "pod"} {
		value, err := toolsArgString(args, key)
		if err != nil {
			return "", err
		}
		values[i] = outward.Segment(value)
	}
	return "/k8s/clusters/" + values[0] + "/pods/" + values[1] + "/" + values[2] + "/logs?" + strings.TrimLeft(toolsOptQuery(args, [][2]string{{"container", "container"}, {"tail", "tail"}, {"since", "since"}, {"previous", "previous"}, {"timestamps", "timestamps"}}), "&"), nil
}
