// Tracker dispatches the account's provider; unsupported operations are explicit.
package issues

import (
	"context"
	"otto/internal/core"
	"strings"
)

type RawQueryKind uint8

const (
	QueryJQL RawQueryKind = iota
	QueryLinearFilter
	QueryNative
)

type RawQuery struct {
	Kind RawQueryKind
	Text string
}
type Tracker struct {
	jira   *JiraClient
	linear *LinearClient
}

func NewTrackerForAccount(account IssueAccount, token string) *Tracker {
	if account.Provider == Linear {
		return &Tracker{linear: NewLinearClient(token)}
	}
	return &Tracker{jira: NewJiraClient(account.BaseURL, account.Email, token)}
}
func (t *Tracker) Provider() IssueProviderKind {
	if t.linear != nil {
		return Linear
	}
	return Jira
}
func (t *Tracker) AsJira() *JiraClient { return t.jira }
func ProviderName(p IssueProviderKind) string {
	if p == Linear {
		return "Linear"
	}
	return "Jira"
}
func (t *Tracker) unsupported(what string) error {
	return core.Error{Kind: core.Invalid, Detail: what + " is not available for " + ProviderName(t.Provider()) + " accounts"}
}
func (t *Tracker) Search(ctx context.Context, q string, project *string, start, limit uint32) ([]IssueSummary, error) {
	if t.jira != nil {
		return t.jira.SearchJQLWindow(ctx, BuildJQL(q, project), start, limit)
	}
	return t.linear.Search(ctx, q, project, start, limit)
}
func (t *Tracker) SearchRaw(ctx context.Context, q RawQuery, start, limit uint32) ([]IssueSummary, error) {
	if t.jira != nil {
		if q.Kind == QueryLinearFilter {
			return nil, invalid("this is a Jira account: use `jql`, not a Linear `filter`")
		}
		return t.jira.SearchJQLWindow(ctx, q.Text, start, limit)
	}
	if q.Kind == QueryJQL {
		return nil, invalid(`this is a Linear account: JQL does not apply — pass ` + "`filter`" + `, a Linear IssueFilter JSON object (e.g. {"state":{"type":{"eq":"started"}}})`)
	}
	return t.linear.SearchFilter(ctx, q.Text, start, limit)
}
func (t *Tracker) CreateIssueChecked(ctx context.Context, req CreateIssueReq) (CreateIssueResp, error) {
	if t.jira != nil {
		return t.jira.CreateIssueChecked(ctx, req)
	}
	problems := append(LocalProblems(req), LinearProblems(req)...)
	if len(problems) > 0 {
		return CreateIssueResp{}, ProblemsError(strings.TrimSpace(req.ProjectKey), strings.TrimSpace(req.IssueType), problems)
	}
	description := ""
	if req.Description != nil {
		description = *req.Description
	}
	created, e := t.linear.CreateIssue(ctx, strings.TrimSpace(req.ProjectKey), strings.TrimSpace(req.IssueType), strings.TrimSpace(req.Summary), description)
	return CreateIssueResp{Key: created.Key, URL: created.URL, Verification: nil}, e
}
func (t *Tracker) DevStatus(ctx context.Context, key string, issueID *string) (DevStatus, error) {
	if t.linear != nil {
		return t.linear.DevStatus(ctx, key)
	}
	id := ""
	if issueID != nil {
		id = *issueID
	}
	if id == "" {
		var e error
		id, e = t.jira.GetIssueID(ctx, key)
		if e != nil {
			return DevStatus{}, e
		}
	}
	return t.jira.DevStatus(ctx, id)
}
func (t *Tracker) AttachmentBytes(ctx context.Context, id string) (string, []byte, error) {
	if t.jira != nil {
		return t.jira.AttachmentBytes(ctx, id)
	}
	return "", nil, t.unsupported("attachment download")
}
func (t *Tracker) Editmeta(ctx context.Context, key string) ([]EditableField, error) {
	if t.jira != nil {
		return t.jira.Editmeta(ctx, key)
	}
	return []EditableField{}, nil
}
func (t *Tracker) UpdateFields(ctx context.Context, key string, fields any) error {
	if t.jira != nil {
		return t.jira.UpdateFields(ctx, key, fields)
	}
	return t.unsupported("editing Jira-shaped fields")
}
func (t *Tracker) ListProjectsPaged(ctx context.Context) ([]IssueProject, bool, error) {
	if t.jira != nil {
		return t.jira.ListProjectsPaged(ctx)
	}
	return t.linear.ListProjectsPaged(ctx)
}
func (t *Tracker) MyWork(ctx context.Context) ([]MyWorkIssue, error) {
	if t.jira != nil {
		return t.jira.MyWork(ctx)
	}
	return t.linear.MyWork(ctx)
}
func (t *Tracker) GetIssue(ctx context.Context, key string) (IssueDetail, error) {
	if t.jira != nil {
		return t.jira.GetIssue(ctx, key)
	}
	return t.linear.GetIssue(ctx, key)
}
func (t *Tracker) GetIssueFull(ctx context.Context, key string) (IssueFull, error) {
	if t.jira != nil {
		return t.jira.GetIssueFull(ctx, key)
	}
	return t.linear.GetIssueFull(ctx, key)
}
func (t *Tracker) ListComments(ctx context.Context, key string) ([]IssueComment, error) {
	if t.jira != nil {
		return t.jira.ListComments(ctx, key)
	}
	return t.linear.ListComments(ctx, key)
}
func (t *Tracker) ListCommentsSince(ctx context.Context, key, since string) ([]IssueComment, error) {
	if t.jira != nil {
		return t.jira.ListCommentsSince(ctx, key, since)
	}
	return t.linear.ListCommentsSince(ctx, key, since)
}
func (t *Tracker) AddComment(ctx context.Context, key, body string) (CommentRef, error) {
	if t.jira != nil {
		return t.jira.AddComment(ctx, key, body)
	}
	return t.linear.AddComment(ctx, key, body)
}
func (t *Tracker) ListTransitions(ctx context.Context, key string) ([]JiraTransition, error) {
	if t.jira != nil {
		return t.jira.ListTransitions(ctx, key)
	}
	return t.linear.ListTransitions(ctx, key)
}
func (t *Tracker) TransitionIssue(ctx context.Context, key, id string) error {
	if t.jira != nil {
		return t.jira.TransitionIssue(ctx, key, id)
	}
	return t.linear.TransitionIssue(ctx, key, id)
}
func (t *Tracker) ListAssignable(ctx context.Context, key string) ([]JiraUser, error) {
	if t.jira != nil {
		return t.jira.ListAssignable(ctx, key)
	}
	return t.linear.ListAssignable(ctx, key)
}
func (t *Tracker) AssignIssue(ctx context.Context, key, id string) error {
	if t.jira != nil {
		return t.jira.AssignIssue(ctx, key, id)
	}
	return t.linear.AssignIssue(ctx, key, id)
}
func (t *Tracker) UpdateDescription(ctx context.Context, key, body string) error {
	if t.jira != nil {
		return t.jira.UpdateDescription(ctx, key, body)
	}
	return t.linear.UpdateDescription(ctx, key, body)
}
func (t *Tracker) CreateIssue(ctx context.Context, project, issueType, summary, description string) (CreatedIssue, error) {
	if t.jira != nil {
		return t.jira.CreateIssue(ctx, project, issueType, summary, description)
	}
	return t.linear.CreateIssue(ctx, project, issueType, summary, description)
}
func (t *Tracker) ListIssueTypes(ctx context.Context, project string) ([]string, error) {
	if t.jira != nil {
		return t.jira.ListIssueTypes(ctx, project)
	}
	return t.linear.ListIssueTypes(ctx, project)
}
