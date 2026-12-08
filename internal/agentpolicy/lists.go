package agentpolicy

// Source personal_agent_policy.rs literal policy lists.
var readOnlyExtraDeny = []string{"room_post", "ask_human_approval", "assistant_remember", "assistant_forget"}
var sensitiveTools = []string{"test_integration"}
var sharingDestinationTools = []string{"create_scheduled_task", "update_scheduled_task"}
var sensitiveKeys = []string{"password", "passwd", "secret", "client_secret", "api_key", "apikey", "access_token", "refresh_token", "private_key", "credential", "credentials", "share", "sharing", "share_with", "visibility", "permissions", "grant", "grants", "invite", "invitees", "collaborators", "acl"}
var sensitiveValueMarkers = []string{"password", "credential", "/share", "/sharing", "/permissions", "/collaborators", "/invitations", "/invite", "/api-keys", "/api_keys", "/apikeys", "/tokens", "/oauth", "/members", "/grants", "/acl", "keychain"}
var approvalPhrases = []string{"ask before", "ask me before", "ask first", "check with me", "confirm before", "confirm with me", "approval before", "approve before", "require approval", "requires approval", "needs approval", "need approval", "get approval", "get my approval", "get my ok"}
var denyPhrases = []string{"never ", "don't ", "dont ", "do not ", "must not ", "mustn't ", "not allowed to "}
var readOnlyPostAllow = []string{"/mcp/otto-tools/invoke", "/mcp/tool-calls", "/mcp/http", "/workspaces/{}/memory/search", "/workspaces/{}/vault/vaults/{}/search", "/workspaces/{}/vault/vaults/{}/okf/validate", "/connections/{}/db/schema/children", "/connections/{}/db/object", "/connections/{}/db/mcp-query", "/workspaces/{}/browser/summarize", "/workspaces/{}/mcp/context-packet", "/brokers/clusters/{}/topics/{}/consume", "/aws/accounts/{}/logs/insights"}
var targetVocab = [][2]string{{"production", "prod"}, {"prod", "prod"}, {"staging", "staging"}, {"main branch", "main"}, {"master", "master"}, {"billing", "billing"}, {"payments", "payment"}, {"payment", "payment"}, {"customers", "customer"}, {"customer", "customer"}, {"finance", "finance"}, {"secrets", "secret"}, {"slack", "slack"}, {"telegram", "telegram"}, {"email", "email"}, {"jira", "jira"}, {"confluence", "confluence"}, {"kubernetes", "k8s"}, {"k8s", "k8s"}, {"database", "db"}, {"merge", "merge"}, {"deploy", "deploy"}, {"delete", "delete"}}
