package findingsrepo

import (
	"context"
	"fmt"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/findingmodel"
	"otto/internal/identity"
	"otto/internal/issues"
	"otto/internal/secrets"
	"otto/internal/state"
	"strings"
	"sync"
)

type JiraWorkflowOptions struct {
	Store    *state.Store
	Workflow *Workflow
	Issues   *issues.Repository
	Clients  *issues.ClientPool
	Secrets  secrets.SecretStore
}
type JiraWorkflow struct{ o JiraWorkflowOptions }

func NewJiraWorkflow(o JiraWorkflowOptions) (*JiraWorkflow, error) {
	if o.Store == nil || o.Workflow == nil || o.Workflow.Store != o.Store || o.Issues == nil || !o.Issues.UsesStore(o.Store) || o.Clients == nil || o.Secrets == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "finding Jira requires same-state workflow, Issues, clients and secrets"}
	}
	return &JiraWorkflow{o}, nil
}

type JiraRequest struct {
	ProjectKey           string
	IssueType, AccountID *string
}

var findingJiraClaims = struct {
	sync.Mutex
	ids map[string]struct{}
}{ids: map[string]struct{}{}}

func claimFindingJira(id string) bool {
	findingJiraClaims.Lock()
	defer findingJiraClaims.Unlock()
	if _, ok := findingJiraClaims.ids[id]; ok {
		return false
	}
	findingJiraClaims.ids[id] = struct{}{}
	return true
}
func releaseFindingJira(id string) {
	findingJiraClaims.Lock()
	delete(findingJiraClaims.ids, id)
	findingJiraClaims.Unlock()
}
func JiraDescription(f findingmodel.Finding) string {
	location := "(no location)"
	if f.Path != nil {
		location = *f.Path
		if f.Line != nil {
			location += fmt.Sprintf(":%d", *f.Line)
			if f.LineEnd != nil && *f.LineEnd != *f.Line {
				location += fmt.Sprintf("-%d", *f.LineEnd)
			}
		}
	}
	fix := "(none)"
	if f.SuggestedFix != nil {
		fix = *f.SuggestedFix
	}
	return fmt.Sprintf("*Otto code-review finding* (`%s`)\n\n*Severity:* %s\n*Location:* {{%s}}\n\n*Evidence:*\n{code}\n%s\n{code}\n\n*Reasoning:* %s\n\n*Suggested fix:* %s", f.ID, f.Severity, location, strings.TrimSpace(f.Evidence), strings.TrimSpace(f.AgentReasoningSummary), strings.TrimSpace(fix))
}
func (j *JiraWorkflow) Convert(ctx context.Context, user identity.User, id string, req JiraRequest) (findingmodel.Finding, error) {
	s := j.o.Workflow
	f, e := s.load(ctx, user, id, auth.Editor)
	if e != nil {
		return f, e
	}
	if f.JiraKey != nil {
		return f, nil
	}
	if !claimFindingJira(id) {
		return f, core.Error{Kind: core.Conflict, Detail: "a Jira issue is already being created for this finding"}
	}
	defer releaseFindingJira(id)
	f, e = s.Findings.GetFull(ctx, id)
	if e != nil || f.JiraKey != nil {
		return f, e
	}
	var account issues.IssueAccount
	if req.AccountID != nil {
		account, e = j.o.Issues.GetAccount(ctx, *req.AccountID)
	} else {
		var accounts []issues.IssueAccount
		accounts, e = j.o.Issues.ListAccounts(ctx, user.ID)
		if e == nil {
			switch len(accounts) {
			case 0:
				e = core.Error{Kind: core.Invalid, Detail: "no Jira account configured"}
			case 1:
				account = accounts[0]
			default:
				e = core.Error{Kind: core.Invalid, Detail: "several Jira accounts are connected: pass account_id"}
			}
		}
	}
	if e != nil {
		return f, e
	}
	if e = auth.AuthorizeOwner(account, user); e != nil {
		return f, e
	}
	token, ok, e := j.o.Secrets.Get(account.TokenRef)
	if e != nil {
		return f, e
	}
	if !ok {
		return f, core.Error{Kind: core.Invalid, Detail: "Jira token missing"}
	}
	kind := "Bug"
	if req.IssueType != nil {
		kind = *req.IssueType
	}
	created, e := j.o.Clients.TrackerForAccount(account, token).CreateIssue(ctx, req.ProjectKey, kind, f.Title, JiraDescription(f))
	if e != nil {
		return f, e
	}
	f, e = s.Findings.SetFields(ctx, id, FindingPatch{JiraKey: &created.Key, JiraURL: &created.URL})
	if e != nil {
		return f, e
	}
	s.audit(ctx, f, "jira_created", actorLabel(user), nil, nil, map[string]any{"jira_key": created.Key, "jira_url": created.URL})
	s.emit(f)
	return f, nil
}
