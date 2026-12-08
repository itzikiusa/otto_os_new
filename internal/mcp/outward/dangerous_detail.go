package outward

import (
	"fmt"
	"otto/internal/orderedjson"
	"strings"
)

// DangerousDetail is the source approval-card description, including concrete
// targets and character (not byte) caps. It grants no capability by itself.
func DangerousDetail(tool string, args any) string {
	short := strings.TrimPrefix(tool, "otto.")
	text := func(key, fallback string) string {
		if value, ok := objectValue(args, key).(string); ok {
			return value
		}
		return fallback
	}
	chars := func(key string, n int) string { v := []rune(text(key, "")); return string(v[:min(len(v), n)]) }
	number := func(key string) int64 {
		if n := I64Lenient(objectValue(args, key)); n != nil {
			return *n
		}
		return 0
	}
	boolean := func(key string) bool { v, _ := objectValue(args, key).(bool); return v }
	switch short {
	case "create_scheduled_task", "update_scheduled_task":
		schedule := objectValue(args, "schedule")
		cadence, ok := objectValue(schedule, "cadence").(string)
		if !ok {
			cadence = "interval"
		}
		if n := I64Lenient(objectValue(schedule, "every_min")); n != nil {
			cadence = fmt.Sprintf("%s (every %d min)", cadence, *n)
		}
		destination, ok := objectValue(objectValue(args, "destination"), "type").(string)
		if !ok {
			destination = "none"
		}
		return fmt.Sprintf("Recurring agent job '%s' — cadence: %s; destination: %s; prompt: %s", text("name", "(unnamed)"), cadence, destination, chars("prompt", 160))
	case "run_workflow":
		return fmt.Sprintf("Run workflow '%s'", text("workflow_id", "?"))
	case "cancel_workflow_run":
		return fmt.Sprintf("Cancel workflow run '%s'", text("run_id", "?"))
	case "query_db":
		node := ""
		if n, ok := objectValue(args, "node").(string); ok {
			node = " (" + n + ")"
		}
		return fmt.Sprintf("Run a database statement that may write, on connection '%s'%s: %s", text("connection_id", "?"), node, chars("statement", 400))
	case "produce_broker_message":
		return fmt.Sprintf("Produce a message to topic '%s' on cluster '%s'", text("topic", "?"), text("cluster_id", "?"))
	case "create_pr":
		return fmt.Sprintf("Open a PR on repo '%s': %s (%s → %s)", text("repo_id", "?"), text("title", ""), text("source_branch", "?"), text("target_branch", "?"))
	case "comment_pr":
		return fmt.Sprintf("Comment on PR #%d of repo '%s'", number("number"), text("repo_id", "?"))
	case "merge_pr":
		extra := ""
		if boolean("delete_source_branch") {
			extra = ", deleting the source branch"
		}
		return fmt.Sprintf("MERGE PR #%d of repo '%s' (strategy: %s%s)", number("number"), text("repo_id", "?"), text("strategy", "provider default"), extra)
	case "start_pr_review":
		return fmt.Sprintf("Start a multi-agent review of PR #%d on repo '%s'", number("pr_number"), text("repo_id", "?"))
	case "create_issue":
		return fmt.Sprintf("Create a %s in project '%s': \"%s\"", text("issue_type", "?"), text("project_key", "?"), text("summary", "?"))
	case "comment_issue":
		return fmt.Sprintf("Comment on issue '%s'", text("key", "?"))
	case "transition_issue":
		return fmt.Sprintf("Transition issue '%s' (transition '%s')", text("key", "?"), text("transition_id", "?"))
	case "api_execute":
		return fmt.Sprintf("API request '%s' executed against environment '%s' (confirm=%t, confirm_new_host=%t) in workspace '%s'", text("request_id", "?"), text("environment_id", "active"), boolean("confirm"), boolean("confirm_new_host"), text("workspace_id", "?"))
	case "api_upsert_request":
		method := []byte(text("method", "?"))
		for i, b := range method {
			if b >= 'a' && b <= 'z' {
				method[i] = b - 32
			}
		}
		return fmt.Sprintf("Save API request '%s' (%s %s) in workspace '%s'", text("name", "?"), method, text("url", "?"), text("workspace_id", "?"))
	case "api_run_automation":
		return fmt.Sprintf("Run API automation '%s' in workspace '%s'", text("automation_id", "?"), text("workspace_id", "?"))
	case "post_swarm_board":
		return fmt.Sprintf("Post to swarm '%s' board", text("swarm_id", "?"))
	case "assistant_remember":
		return "Remember about you (Otto Assistant memory): " + chars("text", 160)
	case "assistant_forget":
		return fmt.Sprintf("Forget your Otto Assistant memories matching '%s'", text("query", "?"))
	case "test_integration":
		return fmt.Sprintf("Send a test message to the '%s' channel of a workspace", text("channel", "?"))
	case "broadcast_message":
		return "Broadcast a message to live agent sessions: " + chars("text", 120)
	case "open_session":
		return fmt.Sprintf("Open a new '%s' agent session in workspace '%s' and hand it an opening prompt", text("provider", "?"), text("workspace_id", "?"))
	case "send_message":
		return fmt.Sprintf("Send a message to agent session '%s': %s", text("session_id", "?"), chars("text", 120))
	case "run_self_improvement":
		return fmt.Sprintf("Run a self-improvement pass on workspace '%s'", text("workspace_id", "?"))
	case "approve_improvement_edit":
		return fmt.Sprintf("Apply self-improvement edit '%s' (mutates skills/config)", text("edit_id", "?"))
	case "reject_improvement_edit":
		return fmt.Sprintf("Reject self-improvement edit '%s'", text("edit_id", "?"))
	case "rollback_improvement_edit":
		return fmt.Sprintf("Roll back applied self-improvement edit '%s'", text("edit_id", "?"))
	case "aws_athena_query":
		return fmt.Sprintf("Run an Athena query (billed per byte scanned) on AWS account '%s' (database '%s', workgroup '%s'): %s", text("account_id", "?"), text("database", "-"), text("workgroup", "-"), chars("sql", 200))
	case "aws_sqs_send":
		return fmt.Sprintf("Send a message to SQS queue '%s' on AWS account '%s'", text("url", "?"), text("account_id", "?"))
	case "aws_sqs_peek":
		return fmt.Sprintf("Peek messages on SQS queue '%s' on AWS account '%s' (increments their receive count; can dead-letter)", text("url", "?"), text("account_id", "?"))
	case "k8s_pod_http":
		port := "?"
		if raw, present := objectLookup(args, "port"); present {
			bytes, _ := orderedjson.Marshal(raw)
			port = string(bytes)
		}
		target := "?"
		if pod, ok := objectValue(args, "pod").(string); ok {
			target = "pod " + pod
		} else if workload, present := objectLookup(args, "workload"); present {
			kind, ok := objectValue(workload, "kind").(string)
			if !ok {
				kind = "?"
			}
			name, ok := objectValue(workload, "name").(string)
			if !ok {
				name = "?"
			}
			target = "every pod of " + kind + "/" + name
		}
		return fmt.Sprintf("HTTP %s %s on port %s of %s in namespace '%s' of cluster '%s'", text("method", "?"), text("path", "?"), port, target, text("namespace", "?"), text("cluster_id", "?"))
	case "k8s_action":
		return fmt.Sprintf("Kubernetes action '%s' on %s/%s in namespace '%s' of cluster '%s'", text("action", "?"), text("kind", "?"), text("name", "?"), text("namespace", "?"), text("cluster_id", "?"))
	case "design_assist":
		return fmt.Sprintf("Start a design agent turn (%s) on design artifact '%s' — it spawns an agent session and commits a new version: %s", text("mode", "refine"), text("artifact_id", "?"), chars("prompt", 160))
	case "design_link":
		return fmt.Sprintf("Link design artifact '%s' %s %s '%s'", text("artifact_id", "?"), text("rel", "?"), text("dst_kind", "?"), text("dst_id", "?"))
	default:
		return fmt.Sprintf("External agent requests the dangerous tool '%s'.", tool)
	}
}
