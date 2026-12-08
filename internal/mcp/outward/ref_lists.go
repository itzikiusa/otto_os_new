package outward

// Literal classifications copied from source outward/refs.rs.
type RefArgsEntry struct{ Tool, Argument, Kind string }

var refArgs = []RefArgsEntry{
	{"query_db_readonly", "connection_id", "connection"},
	{"query_db", "connection_id", "connection"},
	{"get_workflow", "workflow_id", "workflow"},
	{"list_workflow_runs", "workflow_id", "workflow"},
	{"run_workflow", "workflow_id", "workflow"},
	{"list_broker_topics", "cluster_id", "broker_cluster"},
	{"get_broker_topic", "cluster_id", "broker_cluster"},
	{"list_consumer_groups", "cluster_id", "broker_cluster"},
	{"consume_broker_messages", "cluster_id", "broker_cluster"},
	{"produce_broker_message", "cluster_id", "broker_cluster"},
	{"api_get_request", "request_id", "api_request"},
	{"api_history", "request_id", "api_request"},
	{"api_execute", "request_id", "api_request"},
	{"api_execute", "environment_id", "api_environment"},
	{"api_upsert_request", "request_id", "api_request"},
	{"api_run_automation", "automation_id", "api_automation"},
	{"search_issues", "account_id", "issue_account"},
	{"get_issue", "account_id", "issue_account"},
	{"list_issue_transitions", "account_id", "issue_account"},
	{"list_issue_projects", "account_id", "issue_account"},
	{"list_issue_types", "account_id", "issue_account"},
	{"create_issue", "account_id", "issue_account"},
	{"comment_issue", "account_id", "issue_account"},
	{"transition_issue", "account_id", "issue_account"},
	{"search_confluence", "account_id", "issue_account"},
	{"get_confluence_page", "account_id", "issue_account"},
	{"list_confluence_page_comments", "account_id", "issue_account"},
	{"create_confluence_page", "account_id", "issue_account"},
	{"update_confluence_page", "account_id", "issue_account"},
	{"comment_confluence_page", "account_id", "issue_account"},
	{"start_pr_review", "issue_account_id", "issue_account"},
	{"get_swarm", "swarm_id", "swarm"},
	{"list_swarm_runs", "swarm_id", "swarm"},
	{"list_swarm_projects", "swarm_id", "swarm"},
	{"get_swarm_board", "swarm_id", "swarm"},
	{"post_swarm_board", "swarm_id", "swarm"},
	{"vault_dir", "vault_id", "vault"},
	{"vault_read", "vault_id", "vault"},
	{"vault_search", "vault_id", "vault"},
	{"vault_backlinks", "vault_id", "vault"},
	{"vault_tags", "vault_id", "vault"},
	{"vault_graph", "vault_id", "vault"},
	{"vault_okf_validate", "vault_id", "vault"},
	{"vault_write", "vault_id", "vault"},
	{"vault_write_file", "vault_id", "vault"},
	{"vault_rename", "vault_id", "vault"},
	{"vault_delete", "vault_id", "vault"},
	{"design_get", "artifact_id", "design_artifact"},
	{"design_links", "artifact_id", "design_artifact"},
	{"design_assist", "artifact_id", "design_artifact"},
	{"design_link", "artifact_id", "design_artifact"},
	{"get_product_story", "story_id", "product_story"},
	{"get_context_packet", "story_id", "product_story"},
	{"get_scheduled_task", "task_id", "scheduled_task"},
	{"list_scheduled_task_runs", "task_id", "scheduled_task"},
	{"update_scheduled_task", "task_id", "scheduled_task"},
	{"set_scheduled_task_enabled", "task_id", "scheduled_task"},
	{"run_scheduled_task", "task_id", "scheduled_task"},
	{"delete_scheduled_task", "task_id", "scheduled_task"},
	{"create_scheduled_task", "workflow_id", "workflow"},
	{"update_scheduled_task", "workflow_id", "workflow"},
	{"get_proof_pack", "goal_loop_id", "goal_loop"},
	{"room_post", "room_id", "agent_room"},
	{"room_read", "room_id", "agent_room"},
	{"aws_s3_list_buckets", "account_id", "aws_account"},
	{"aws_s3_list_objects", "account_id", "aws_account"},
	{"aws_s3_preview", "account_id", "aws_account"},
	{"aws_sqs_list_queues", "account_id", "aws_account"},
	{"aws_sqs_peek", "account_id", "aws_account"},
	{"aws_sqs_send", "account_id", "aws_account"},
	{"aws_ec2_list_instances", "account_id", "aws_account"},
	{"aws_athena_list_tables", "account_id", "aws_account"},
	{"aws_athena_query", "account_id", "aws_account"},
	{"aws_athena_get_query", "account_id", "aws_account"},
	{"aws_eks_list_clusters", "account_id", "aws_account"},
	{"aws_logs_list_groups", "account_id", "aws_account"},
	{"aws_logs_filter", "account_id", "aws_account"},
	{"aws_logs_insights", "account_id", "aws_account"},
	{"aws_logs_get_insights", "account_id", "aws_account"},
	{"k8s_get_resources", "cluster_id", "k8s_cluster"},
	{"k8s_describe", "cluster_id", "k8s_cluster"},
	{"k8s_logs", "cluster_id", "k8s_cluster"},
	{"k8s_top", "cluster_id", "k8s_cluster"},
	{"k8s_health", "cluster_id", "k8s_cluster"},
	{"k8s_action", "cluster_id", "k8s_cluster"},
	{"k8s_pod_http", "cluster_id", "k8s_cluster"},
	{"k8s_pod_actions_list", "cluster_id", "k8s_cluster"},
}

func RefArgs() []RefArgsEntry { return append([]RefArgsEntry(nil), refArgs...) }

type DirectoryToolsEntry struct{ Tool, Kind string }

var directoryTools = []DirectoryToolsEntry{
	{"list_workspaces", "workspace"},
	{"list_workflows", "workflow"},
	{"list_connections", "connection"},
	{"list_broker_clusters", "broker_cluster"},
	{"list_swarms", "swarm"},
	{"list_scheduled_tasks", "scheduled_task"},
	{"list_goal_loops", "goal_loop"},
	{"list_agent_rooms", "agent_room"},
	{"list_issue_accounts", "issue_account"},
	{"list_product_stories", "product_story"},
}

func DirectoryTools() []DirectoryToolsEntry {
	return append([]DirectoryToolsEntry(nil), directoryTools...)
}

type PinProbesEntry struct{ Tool, Argument, RoutePrefix, JSONPointer string }

var pinProbes = []PinProbesEntry{
	{"get_workflow_run", "run_id", "/api/v1/workflow-runs/", "/workspace_id"},
	{"cancel_workflow_run", "run_id", "/api/v1/workflow-runs/", "/workspace_id"},
	{"get_session", "session_id", "/api/v1/sessions/", "/workspace_id"},
	{"wait_session", "session_id", "/api/v1/sessions/", "/workspace_id"},
	{"send_message", "session_id", "/api/v1/sessions/", "/workspace_id"},
	{"get_improvement_run", "run_id", "/api/v1/improvement/runs/", "/run/workspace_id"},
}

func PinProbes() []PinProbesEntry { return append([]PinProbesEntry(nil), pinProbes...) }

var designWSTools = []string{"design_get", "design_links", "design_assist", "design_link"}

func DesignWSTools() []string { return append([]string(nil), designWSTools...) }

var pinNarrowTools = []string{"design_list", "design_search", "list_design_projects", "ask_human_approval"}

func PinNarrowTools() []string { return append([]string(nil), pinNarrowTools...) }

var pinUnverifiable = []string{"create_work_item", "list_swarm_tasks", "list_findings", "get_finding", "approve_improvement_edit", "reject_improvement_edit", "rollback_improvement_edit", "assistant_remember", "assistant_forget", "assistant_recall"}

func PinUnverifiable() []string { return append([]string(nil), pinUnverifiable...) }

var pinGlobalTools = []string{"search_issues", "get_issue", "list_issue_transitions", "list_issue_projects", "list_issue_types", "create_issue", "comment_issue", "transition_issue", "search_confluence", "get_confluence_page", "list_confluence_page_comments", "create_confluence_page", "update_confluence_page", "comment_confluence_page", "get_product_story", "get_usage_summary", "list_bundled_skills"}
