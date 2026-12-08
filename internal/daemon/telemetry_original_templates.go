package daemon

// originalSelectedTemplate preserves original1f telemetry identities for these
// exact already-selected bindings only. Routing, parameter keys and authority
// continue using the original Go descriptor. Both forms are actual callers:
// Gin supplies colon captures; leaf bindings may already use brace captures.
// This is metadata aliasing, never matching against a request URL.
func originalSelectedTemplate(pattern string) string {
	switch pattern {
	case "/api/v1/workspaces/{id}/__e2e/review", "/api/v1/workspaces/:id/__e2e/review":
		return "/api/v1/workspaces/{ws}/__e2e/review"
	case "/api/v1/workspaces/{id}/__e2e/findings", "/api/v1/workspaces/:id/__e2e/findings":
		return "/api/v1/workspaces/{ws}/__e2e/findings"
	case "/api/v1/workspaces/{wid}/workgraph/approvals/{id}/decide", "/api/v1/workspaces/:wid/workgraph/approvals/:id/decide":
		return "/api/v1/workspaces/{wid}/workgraph/approvals/{aid}/decide"
	case "/api/v1/scheduled-tasks/runs/{id}/report", "/api/v1/scheduled-tasks/runs/:id/report":
		return "/api/v1/scheduled-tasks/runs/{run_id}/report"
	case "/api/v1/scheduled-tasks/runs/{id}/cancel", "/api/v1/scheduled-tasks/runs/:id/cancel":
		return "/api/v1/scheduled-tasks/runs/{run_id}/cancel"
	case "/api/v1/workspaces/{id}/repo-rules", "/api/v1/workspaces/:id/repo-rules":
		return "/api/v1/workspaces/{ws}/repo-rules"
	case "/api/v1/connections/{id}/sftp/transfers/{transfer}/cancel", "/api/v1/connections/:id/sftp/transfers/:transfer/cancel":
		return "/api/v1/connections/{id}/sftp/transfers/{transfer_id}/cancel"
	}
	return pattern
}
