// Source RefKind literals; see testdata/kinds-provenance.json.
package agentrefs

var sourceKinds = []Kind{
	{Key: "workspace", Noun: "workspace", Scope: Global, List: "/api/v1/workspaces", Names: []string{"name"}, ListTool: "list_workspaces", SoleDefault: false, Keep: []string{"id", "name", "root_path", "archived", "my_role"}},
	{Key: "workflow", Noun: "workflow", Scope: Workspace, List: "/api/v1/workspaces/{ws}/workflows", Names: []string{"name"}, ListTool: "list_workflows", SoleDefault: false, Keep: []string{"id", "name", "description", "workspace_id", "version", "updated_at"}},
	{Key: "connection", Noun: "connection", Scope: Workspace, List: "/api/v1/workspaces/{ws}/connections", Names: []string{"name"}, ListTool: "list_connections", SoleDefault: false, Keep: []string{"id", "name", "kind", "environment", "read_only", "workspace_id", "section_id"}},
	{Key: "broker_cluster", Noun: "broker cluster", Scope: Workspace, List: "/api/v1/workspaces/{ws}/brokers/clusters", Names: []string{"name"}, ListTool: "list_broker_clusters", SoleDefault: false, Keep: []string{"id", "name", "workspace_id", "bootstrap_servers", "security_protocol", "environment", "read_only"}},
	{Key: "swarm", Noun: "swarm", Scope: Workspace, List: "/api/v1/workspaces/{ws}/swarm/swarms", Names: []string{"name"}, ListTool: "list_swarms", SoleDefault: false, Keep: []string{"id", "name", "description", "status", "workspace_id", "preset_slug"}},
	{Key: "scheduled_task", Noun: "scheduled task", Scope: Workspace, List: "/api/v1/workspaces/{ws}/scheduled-tasks", Names: []string{"name"}, ListTool: "list_scheduled_tasks", SoleDefault: false},
	{Key: "goal_loop", Noun: "goal loop", Scope: Workspace, List: "/api/v1/workspaces/{ws}/goal-loops", Names: []string{"name"}, ListTool: "list_goal_loops", SoleDefault: false, Keep: []string{"id", "name", "workspace_id", "repo_path", "status", "created_at", "updated_at"}},
	{Key: "agent_room", Noun: "agent room", Scope: Workspace, List: "/api/v1/workspaces/{ws}/agent-rooms", Names: []string{"name"}, ListTool: "list_agent_rooms", SoleDefault: false, Row: "room"},
	{Key: "canvas_scene", Noun: "canvas scene", Scope: Workspace, List: "/api/v1/workspaces/{ws}/canvas/scenes", Names: []string{"title"}, ListTool: "canvas_list_scenes", SoleDefault: false},
	{Key: "product_story", Noun: "product story", Scope: Library, List: "/api/v1/workspaces/{ws}/product/stories", Names: []string{"source_key", "title"}, ListTool: "list_product_stories", SoleDefault: false, Keep: []string{"id", "workspace_id", "source_kind", "source_key", "title", "url", "issue_type", "stage", "tree_kind", "parent_id"}},
	{Key: "vault", Noun: "vault", Scope: Library, List: "/api/v1/workspaces/{ws}/vault/vaults", Names: []string{"name"}, ListTool: "vault_list", SoleDefault: false},
	{Key: "api_request", Noun: "saved API request", Scope: Workspace, List: "/api/v1/workspaces/{ws}/api-client/overview?kind=requests", Names: []string{"name"}, ListTool: "api_list", SoleDefault: false, Rows: "requests"},
	{Key: "api_automation", Noun: "API automation", Scope: Workspace, List: "/api/v1/workspaces/{ws}/api-client/overview?kind=automations", Names: []string{"name"}, ListTool: "api_list", SoleDefault: false, Rows: "automations"},
	{Key: "api_environment", Noun: "API environment", Scope: Workspace, List: "/api/v1/workspaces/{ws}/api-client/overview?kind=environments", Names: []string{"name"}, ListTool: "api_list", SoleDefault: false, Rows: "environments"},
	{Key: "issue_account", Noun: "issue (Jira/Confluence) account", Scope: Global, List: "/api/v1/issue/accounts", Names: []string{"label", "email", "base_url"}, ListTool: "list_issue_accounts", SoleDefault: true},
	{Key: "aws_account", Noun: "AWS account", Scope: Global, List: "/api/v1/aws/accounts", Names: []string{"name", "profile"}, ListTool: "aws_list_accounts", SoleDefault: false},
	{Key: "k8s_cluster", Noun: "Kubernetes cluster", Scope: Global, List: "/api/v1/k8s/clusters", Names: []string{"name", "context_name"}, ListTool: "k8s_list_clusters", SoleDefault: false, Keep: []string{"id", "name", "source", "context_name", "default_namespace", "environment", "known_namespaces", "capabilities"}},
	{Key: "design_artifact", Noun: "design artifact", Scope: Global, List: "/api/v1/design/artifacts?limit=500", Names: []string{"title"}, ListTool: "design_list", SoleDefault: false},
}
