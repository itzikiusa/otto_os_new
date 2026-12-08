package outward

import (
	"fmt"
	"otto/internal/orderedjson"
)

func gitRoute(tool string, args any) (SelfCall, error) {
	b := routeBuilder{args: args}
	switch tool {
	case "open_pr_draft":
		repo, base := b.required("repo_id"), b.required("base")
		return b.finish("POST", "/api/v1/repos/"+Segment(repo)+"/pr/draft", map[string]any{"base": base})
	case "list_repos":
		path := "/api/v1/git/repos/directory"
		if ws, ok := b.text("workspace_id"); ok && ws != "" {
			path += "?workspace_id=" + Segment(ws)
		}
		return b.finish("GET", path, nil)
	case "git_status":
		return b.finish("GET", b.path("/api/v1/repos/%s/status", "repo_id"), nil)
	case "list_prs":
		return b.finish("GET", b.optionalQuery(b.path("/api/v1/repos/%s/prs", "repo_id"), QueryPair{"state", "state"}, QueryPair{"page", "page"}, QueryPair{"per_page", "per_page"}), nil)
	case "list_pr_reviews", "get_pr_checks", "get_pr_diff", "get_pr":
		repo := b.required("repo_id")
		key := "number"
		if tool == "list_pr_reviews" {
			key = "pr_number"
		}
		number := b.integer(key)
		path := fmt.Sprintf("/api/v1/repos/%s/prs/%d", Segment(repo), number)
		switch tool {
		case "list_pr_reviews":
			path += "/reviews"
		case "get_pr_checks":
			path += "/checks"
		case "get_pr_diff":
			path = b.optionalQuery(path+"/diff", QueryPair{"summary", "summary"}, QueryPair{"path", "path"}, QueryPair{"old_path", "old_path"}, QueryPair{"full", "full"})
		}
		return b.finish("GET", path, nil)
	case "merge_pr":
		repo := b.required("repo_id")
		number := b.integer("number")
		body := orderedjson.New()
		if value, ok := b.text("strategy"); ok && value != "" {
			body.Set("strategy", value)
		}
		if value, ok := objectValue(args, "delete_source_branch").(bool); ok {
			body.Set("delete_source_branch", value)
		}
		return b.finish("POST", fmt.Sprintf("/api/v1/repos/%s/prs/%d/merge", Segment(repo), number), body)
	case "create_pr":
		repo := b.required("repo_id")
		body := orderedjson.New()
		for _, key := range []string{"title", "description", "source_branch", "target_branch"} {
			body.Set(key, b.required(key))
		}
		if value, ok := objectValue(args, "draft").(bool); ok {
			body.Set("draft", value)
		}
		if value, ok := objectValue(args, "reviewers").([]any); ok {
			body.Set("reviewers", cloneValue(value))
		}
		if value, ok := b.text("proof_pack_id"); ok && value != "" {
			body.Set("proof_pack_id", value)
		}
		return b.finish("POST", "/api/v1/repos/"+Segment(repo)+"/prs", body)
	case "comment_pr":
		repo := b.required("repo_id")
		number := b.integer("number")
		body := orderedjson.New()
		body.Set("body", b.required("body"))
		body.Set("path", nil)
		body.Set("line", nil)
		body.Set("in_reply_to", nil)
		for _, key := range []string{"path", "in_reply_to"} {
			if value, ok := b.text(key); ok {
				body.Set(key, value)
			}
		}
		if value := U64Lenient(objectValue(args, "line")); value != nil {
			body.Set("line", *value)
		}
		return b.finish("POST", fmt.Sprintf("/api/v1/repos/%s/prs/%d/comments", Segment(repo), number), body)
	case "start_pr_review":
		repo := b.required("repo_id")
		number := b.integer("pr_number")
		body := orderedjson.New()
		for _, key := range []string{"context", "issue_key", "issue_account_id"} {
			if value, ok := b.text(key); ok && value != "" {
				body.Set(key, value)
			}
		}
		return b.finish("POST", fmt.Sprintf("/api/v1/repos/%s/prs/%d/review", Segment(repo), number), body)
	default:
		return SelfCall{}, unknownTool(tool)
	}
}
func workflowBrokerRoute(tool string, args any) (SelfCall, error) {
	b := routeBuilder{args: args}
	switch tool {
	case "list_workflows":
		return b.finish("GET", b.path("/api/v1/workspaces/%s/workflows", "workspace_id"), nil)
	case "get_workflow":
		return b.finish("GET", b.path("/api/v1/workflows/%s", "workflow_id"), nil)
	case "list_workflow_runs":
		path := b.path("/api/v1/workflows/%s/runs", "workflow_id")
		summary := true
		if value, ok := objectValue(args, "summary").(bool); ok {
			summary = value
		}
		return b.finish("GET", fmt.Sprintf("%s?summary=%t", path, summary), nil)
	case "get_workflow_run":
		return b.finish("GET", b.path("/api/v1/workflow-runs/%s", "run_id"), nil)
	case "run_workflow":
		path := b.path("/api/v1/workflows/%s/run", "workflow_id")
		body := orderedjson.New()
		if value, ok := b.value("input"); ok {
			body.Set("input", cloneValue(value))
		}
		for _, key := range []string{"start_node", "review_mode"} {
			if value, ok := b.text(key); ok {
				body.Set(key, value)
			}
		}
		return b.finish("POST", path, body)
	case "cancel_workflow_run":
		return b.finish("POST", b.path("/api/v1/workflow-runs/%s/cancel", "run_id"), map[string]any{})
	case "list_broker_clusters":
		return b.finish("GET", b.path("/api/v1/workspaces/%s/brokers/clusters", "workspace_id"), nil)
	case "list_broker_topics", "list_consumer_groups":
		path := b.path("/api/v1/brokers/clusters/%s/", "cluster_id")
		suffix := "topics"
		if tool == "list_consumer_groups" {
			suffix = "groups"
		}
		return b.finish("GET", path+suffix, nil)
	case "get_broker_topic":
		return b.finish("GET", b.path("/api/v1/brokers/clusters/%s/topics/%s", "cluster_id", "topic"), nil)
	case "consume_broker_messages", "produce_broker_message":
		path := b.path("/api/v1/brokers/clusters/%s/topics/%s/", "cluster_id", "topic")
		body := orderedjson.New()
		suffix := "consume"
		if tool == "produce_broker_message" {
			suffix = "produce"
			body.Set("value", b.required("value"))
			if value, ok := b.text("key"); ok {
				body.Set("key", value)
			}
		}
		if value := I64Lenient(objectValue(args, "partition")); value != nil {
			body.Set("partition", *value)
		}
		if tool == "produce_broker_message" {
			if value, ok := objectValue(args, "confirm").(bool); ok {
				body.Set("confirm", value)
			}
		} else {
			if value := U64Lenient(objectValue(args, "limit")); value != nil {
				body.Set("limit", *value)
			}
			if value, ok := b.text("value_filter"); ok {
				body.Set("value_filter", value)
			}
		}
		return b.finish("POST", path+suffix, body)

	default:
		return SelfCall{}, unknownTool(tool)
	}
}
