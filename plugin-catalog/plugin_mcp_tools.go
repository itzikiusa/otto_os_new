package main

// packageMCPTools records canonical, host-owned read capabilities in the
// package descriptor. Keep their owner mapping in sync with the Rust host's
// registered_package_tools. The descriptor does not confer execution rights.
func packageMCPTools(slug string) []string {
	switch slug {
	case "agents":
		return []string{"list_sessions", "get_session"}
	case "api":
		return []string{"api_list", "api_get_request"}
	case "aws":
		return []string{"aws_list_accounts"}
	case "browser":
		return []string{"sim_list"}
	case "ci":
		return []string{"jenkins_list_controllers", "jenkins_list_jobs"}
	case "connectors":
		return []string{"db_schema", "db_children", "db_object"}
	case "containers":
		return []string{"containers_status"}
	case "git":
		return []string{"list_repos", "git_status"}
	case "home":
		return []string{"list_workspaces"}
	case "ide":
		return []string{"ide_list_projects"}
	case "insights":
		return []string{"insights_list_reports"}
	case "kubernetes":
		return []string{"k8s_list_clusters"}
	case "mcp":
		return []string{"mcp_pending_approval_count"}
	case "personal-agents":
		return []string{"list_personal_agents", "list_scheduled_tasks"}
	case "product":
		return []string{"list_product_stories"}
	case "rooms":
		return []string{"rooms_summary"}
	case "skills-lab":
		return []string{"list_bundled_skills"}
	case "threads":
		return []string{"thread_list", "list_thread_flows"}
	case "usage":
		return []string{"get_usage_summary"}
	case "vault":
		return []string{"vault_list", "vault_dir"}
	case "workflows":
		return []string{"list_workflows", "list_workflow_runs"}
	default:
		return []string{}
	}
}
