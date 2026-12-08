// Source profiles/mod.rs static groups/presets, copied without policy changes.
package profiles

var sourceGroups = []ToolGroup{
	{ID: "database", Label: "Database", Description: "Database connections: schema, objects, queries and approval-gated writes.", Prefixes: []string{"db_"}, Exact: []string{"list_connections", "query_db_readonly", "query_db"}},
	{ID: "issues", Label: "Issues (Jira)", Description: "Search, read, create, comment on and transition Jira issues.", Prefixes: []string{}, Exact: []string{"search_issues", "get_issue", "create_issue", "comment_issue", "transition_issue", "list_issue_transitions", "list_issue_accounts", "list_issue_projects", "list_issue_types"}},
	{ID: "confluence", Label: "Confluence", Description: "Search, read, create, update and comment on Confluence pages.", Prefixes: []string{}, Exact: []string{"search_confluence", "get_confluence_page", "create_confluence_page", "update_confluence_page", "comment_confluence_page", "list_confluence_page_comments"}},
	{ID: "git", Label: "Git & PRs", Description: "Repositories, status, pull requests, PR drafts and merges.", Prefixes: []string{}, Exact: []string{"list_repos", "git_status", "list_prs", "get_pr", "get_pr_diff", "get_pr_checks", "comment_pr", "create_pr", "merge_pr", "open_pr_draft"}},
	{ID: "code_review", Label: "Code review", Description: "Multi-agent PR reviews and their findings.", Prefixes: []string{}, Exact: []string{"start_pr_review", "list_pr_reviews", "git_pr_review", "list_findings", "get_finding"}},
	{ID: "sessions", Label: "Sessions & agents", Description: "Open, message and wait on agent sessions; agent rooms.", Prefixes: []string{}, Exact: []string{"list_sessions", "get_session", "open_session", "send_message", "broadcast_message", "wait_session", "list_agent_rooms", "room_post", "room_read"}},
	{ID: "context", Label: "Workspace & context", Description: "Workspaces, code search, context packets, memory, usage, skills and asking a person for approval.", Prefixes: []string{}, Exact: []string{"list_workspaces", "search_codebase", "get_context_packet", "get_proof_pack", "search_memory", "usage_summary", "get_usage_summary", "list_bundled_skills", "ask_human_approval"}},
	{ID: "aws", Label: "AWS", Description: "AWS console: S3, SQS, EC2, EKS, Athena and CloudWatch Logs.", Prefixes: []string{"aws_"}, Exact: []string{}},
	{ID: "kubernetes", Label: "Kubernetes", Description: "Kubernetes console: resources, logs, health, pod HTTP and actions.", Prefixes: []string{"k8s_"}, Exact: []string{}},
	{ID: "browser", Label: "Browser", Description: "The in-app browser: navigate, read, query and summarize pages.", Prefixes: []string{"browser_"}, Exact: []string{}},
	{ID: "vault", Label: "Vault & docs", Description: "Vault documentation (read, search, write) and the Workbench scratch file.", Prefixes: []string{"vault_", "workbench_"}, Exact: []string{}},
	{ID: "automation", Label: "Workflows & automation", Description: "Workflows, scheduled tasks, goal loops and self-improvement runs.", Prefixes: []string{}, Exact: []string{"list_workflows", "get_workflow", "run_workflow", "list_workflow_runs", "get_workflow_run", "cancel_workflow_run", "list_scheduled_tasks", "get_scheduled_task", "create_scheduled_task", "update_scheduled_task", "delete_scheduled_task", "run_scheduled_task", "set_scheduled_task_enabled", "list_scheduled_task_runs", "list_goal_loops", "run_goal_loop", "run_self_improvement", "get_self_improvement_config", "list_improvement_runs", "get_improvement_run", "list_improvement_edits", "approve_improvement_edit", "reject_improvement_edit", "rollback_improvement_edit"}},
	{ID: "swarm", Label: "Swarm & work items", Description: "Agent swarms, their boards, runs, projects and work items.", Prefixes: []string{"swarm_"}, Exact: []string{"list_swarms", "get_swarm", "get_swarm_board", "post_swarm_board", "list_swarm_runs", "list_swarm_projects", "list_swarm_tasks", "create_work_item"}},
	{ID: "design", Label: "Design & canvas", Description: "Design Hall artifacts and links, and canvas scenes.", Prefixes: []string{"design_", "canvas_"}, Exact: []string{"list_design_projects"}},
	{ID: "brokers", Label: "Message brokers", Description: "Kafka clusters, topics, consumer groups, consume and produce.", Prefixes: []string{}, Exact: []string{"list_broker_clusters", "list_broker_topics", "get_broker_topic", "list_consumer_groups", "consume_broker_messages", "produce_broker_message"}},
	{ID: "api", Label: "API client", Description: "Saved API requests, history and automations.", Prefixes: []string{"api_"}, Exact: []string{}},
	{ID: "product", Label: "Product stories", Description: "Product story analysis.", Prefixes: []string{}, Exact: []string{"list_product_stories", "get_product_story", "product_story"}},
	{ID: "assistant", Label: "Assistant", Description: "The personal assistant's memory, tasks and reminders.", Prefixes: []string{"assistant_"}, Exact: []string{}},
	{ID: "channels", Label: "Channels", Description: "Slack / Telegram integrations.", Prefixes: []string{}, Exact: []string{"list_integrations", "test_integration"}},
	{ID: "ui", Label: "App UI control", Description: "Drive the Otto app's UI (needs the per-session Allow UI control grant).", Prefixes: []string{"ui_"}, Exact: []string{}},
	{ID: "external", Label: "External MCP servers", Description: "Tools of the governed external MCP servers (mcp__server__tool).", Prefixes: []string{"mcp__"}, Exact: []string{}},
}

var sourcePresets = []Preset{
	{ID: "full", Name: "Full", AllTools: true, Groups: []string{}},
	{ID: "database", Name: "Database", AllTools: false, Groups: []string{"database"}},
	{ID: "issues", Name: "Issues", AllTools: false, Groups: []string{"issues", "confluence"}},
	{ID: "git", Name: "Git & PRs", AllTools: false, Groups: []string{"git", "code_review"}},
	{ID: "cloud", Name: "Cloud", AllTools: false, Groups: []string{"aws", "kubernetes"}},
}
