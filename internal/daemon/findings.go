package daemon

import (
	"github.com/gin-gonic/gin"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/findingsrepo"
	"otto/internal/httpjson"
	"otto/internal/mcp/caller"
	"otto/internal/orderedjson"
	"otto/internal/reporules"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"unicode/utf8"
)

var findingManualRoutes = []authRoute{
	{"/api/v1/findings/:id", []string{"GET", "HEAD"}},
	{"/api/v1/findings/:id/jira", []string{"POST"}},
	{"/api/v1/findings/:id/accept", []string{"POST"}},
	{"/api/v1/findings/:id/waive", []string{"POST"}},
	{"/api/v1/findings/:id/false-positive", []string{"POST"}},
	{"/api/v1/findings/:id/require-approval", []string{"POST"}},
	{"/api/v1/findings/:id/approve", []string{"POST"}},
	{"/api/v1/findings/:id/repo-rule", []string{"POST"}},
}

// Manual triage borrows the daemon's actual state and broadcast bus. No detached
// work is started; dispatchManualHTTP owns accepted request IO and shutdown joins.
func mountFindingManual(router *gin.Engine, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, bus *events.Bus, issues *issuesRuntime, credentials secrets.SecretStore) error {
	service, e := findingsrepo.NewWorkflow(findingsrepo.WorkflowOptions{Store: store, Findings: findingsrepo.New(store), FindingEvents: findingsrepo.NewEvents(store), Rules: reporules.New(store), Workspaces: workspaces.New(store), Bus: bus})
	if e != nil {
		return e
	}
	if issues == nil {
		return forbidden("finding Jira requires Issues runtime")
	}
	jira, e := findingsrepo.NewJiraWorkflow(findingsrepo.JiraWorkflowOptions{Store: store, Workflow: service, Issues: issues.repo, Clients: issues.clients, Secrets: credentials})
	if e != nil {
		return e
	}
	resolve := awsFullAuthContext(tokens)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, e := resolve(r)
		if e != nil {
			WriteProblem(w, e)
			return
		}
		if a.MCPOnly {
			WriteProblem(w, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		p := strings.Split(r.URL.EscapedPath(), "/")
		action := ""
		if len(p) == 6 {
			action = p[5]
		}
		human := caller.IsHuman(a)
		read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
		if !human && !read && action == "approve" {
			WriteProblem(w, forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"))
			return
		}
		r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		if e = policy.managedWrite(r, a); e != nil {
			WriteProblem(w, e)
			return
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			WriteProblem(w, forbidden(detail))
			return
		}
		need := access.Edit
		if r.Method == "GET" {
			need = access.View
		}
		if e = policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Git, need, "requires git:"+need.String()); e != nil {
			WriteProblem(w, e)
			return
		}
		id, e := url.PathUnescape(p[4])
		if e != nil || !utf8.ValidString(id) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
			return
		}
		var result any
		switch action {
		case "":
			result, e = service.Detail(r.Context(), a.EffectiveUser, id)
		case "jira":
			fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "JiraReq", Fields: []httpjson.Field{{Name: "project_key", Kind: httpjson.String, Required: true}, {Name: "issue_type", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "account_id", Kind: httpjson.String, Nullable: true, Default: true}}})
			if !ok {
				return
			}
			result, e = jira.Convert(r.Context(), a.EffectiveUser, id, findingsrepo.JiraRequest{ProjectKey: *httpjson.StringField(fields, "project_key"), IssueType: httpjson.StringField(fields, "issue_type"), AccountID: httpjson.StringField(fields, "account_id")})
		case "accept":
			result, e = service.Accept(r.Context(), a.EffectiveUser, id)
		case "require-approval":
			result, e = service.RequireApproval(r.Context(), a.EffectiveUser, id)
		case "waive", "false-positive":
			fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "ReasonReq", Fields: []httpjson.Field{{Name: "reason", Kind: httpjson.String, Nullable: true, Default: true}}})
			if !ok {
				return
			}
			reason := httpjson.StringField(fields, "reason")
			if action == "waive" {
				result, e = service.Waive(r.Context(), a.EffectiveUser, id, reason)
			} else {
				result, e = service.FalsePositive(r.Context(), a.EffectiveUser, id, reason)
			}
		case "approve":
			fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "ApproveReq", Fields: []httpjson.Field{{Name: "decision", Kind: httpjson.String, Required: true}, {Name: "note", Kind: httpjson.String, Nullable: true, Default: true}}})
			if !ok {
				return
			}
			result, e = service.Approve(r.Context(), a.EffectiveUser, id, *httpjson.StringField(fields, "decision"), httpjson.StringField(fields, "note"))
		case "repo-rule":
			fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "RepoRuleReq", Fields: []httpjson.Field{{Name: "title", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "body", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "glob", Kind: httpjson.String, Nullable: true, Default: true}}})
			if !ok {
				return
			}
			result, e = service.ToRepoRule(r.Context(), a.EffectiveUser, id, findingsrepo.RepoRuleRequest{Title: httpjson.StringField(fields, "title"), Body: httpjson.StringField(fields, "body"), Glob: httpjson.StringField(fields, "glob")})
		}
		if e != nil {
			WriteProblem(w, e)
			return
		}
		b, e := orderedjson.Marshal(result)
		if e != nil {
			WriteProblem(w, e)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		if r.Method != "HEAD" {
			_, _ = w.Write(b)
		}
	})
	for _, route := range findingManualRoutes {
		for _, method := range route.methods {
			router.Handle(method, route.path, gin.WrapH(handler))
		}
	}
	return nil
}
