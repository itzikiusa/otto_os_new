package issues

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"strings"
	"sync"
)

func (c *JiraClient) issueURL(key string) string {
	return c.t.base + "/rest/api/3/issue/" + pathSeg(key)
}
func (c *JiraClient) sendJSON(ctx context.Context, method, target string, payload any, what string) (*http.Response, error) {
	raw, e := orderedjson.Marshal(payload)
	if e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: what + " request: " + e.Error()}
	}
	return c.t.send(ctx, method, target, raw, http.Header{"Accept": {"application/json"}, "Content-Type": {"application/json"}}, what)
}
func (c *JiraClient) writeJSON(ctx context.Context, method, target string, payload any, what string) error {
	resp, e := c.sendJSON(ctx, method, target, payload, what)
	if e == nil {
		resp.Body.Close()
	}
	return e
}
func (c *JiraClient) GetIssue(ctx context.Context, key string) (IssueDetail, error) {
	body, e := c.getJSON(ctx, c.issueURL(key), url.Values{"fields": {"summary,status,issuetype,assignee,description"}}, "jira issue "+key, "jira issue")
	if e != nil {
		return IssueDetail{}, e
	}
	f := issueValueAt(body, "fields")
	md := ""
	if desc := issueValueAt(f, "description"); desc != nil {
		md = ADFToMarkdown(desc)
	}
	return IssueDetail{Key: key, Summary: issueStringAt(f, "summary"), Status: issueStringAt(f, "status", "name"), IssueType: issueStringAt(f, "issuetype", "name"), URL: c.t.base + "/browse/" + key, Description: md, Assignee: issueStringAt(f, "assignee", "displayName")}, nil
}
func (c *JiraClient) GetIssueFull(ctx context.Context, key string) (IssueFull, error) {
	body, e := c.getJSON(ctx, c.issueURL(key), url.Values{"expand": {"changelog,names,renderedFields"}, "fields": {"*all"}}, "jira issue full "+key, "jira get_issue_full")
	if e != nil {
		return IssueFull{}, e
	}
	return ParseIssueFull(body, issueValueAt(body, "names"), c.t.base), nil
}
func (c *JiraClient) GetIssueID(ctx context.Context, key string) (string, error) {
	body, e := c.getJSON(ctx, c.issueURL(key), url.Values{"fields": {"id"}}, "jira issue id "+key, "jira get_issue_id")
	if e != nil {
		return "", e
	}
	return issueStringAt(body, "id"), nil
}
func (c *JiraClient) AddComment(ctx context.Context, key, bodyText string) (CommentRef, error) {
	adf, e := MarkdownToADF(bodyText)
	if e != nil {
		return CommentRef{}, e
	}
	resp, e := c.sendJSON(ctx, "POST", c.issueURL(key)+"/comment", map[string]any{"body": adf}, "jira add_comment "+key)
	if e != nil {
		return CommentRef{}, e
	}
	body, e := issueResponseJSON(resp, "jira add_comment")
	if e != nil {
		return CommentRef{}, e
	}
	return CommentRef{ID: issueStringAt(body, "id"), URL: issueOptionalString(body, "self")}, nil
}
func (c *JiraClient) DevStatus(ctx context.Context, issueID string) (DevStatus, error) {
	if e := c.t.ensureTLS(); e != nil {
		return DevStatus{}, e
	}
	apps := []string{"github", "bitbucket", "gitlab", "stash"}
	types := []string{"pullrequest", "branch", "repository"}
	results := make([]any, 12)
	var wg sync.WaitGroup
	for ai, app := range apps {
		for di, kind := range types {
			index := ai*3 + di
			wg.Add(1)
			go func() {
				defer wg.Done()
				target := issueQuery(c.t.base+"/rest/dev-status/latest/issue/detail", url.Values{"issueId": {issueID}, "applicationType": {app}, "dataType": {kind}})
				resp, e := c.t.directRaw(ctx, "GET", target, nil, http.Header{"Accept": {"application/json"}})
				if e != nil {
					return
				}
				if resp.StatusCode < 200 || resp.StatusCode >= 300 {
					resp.Body.Close()
					return
				}
				body, e := issueResponseJSON(resp, "jira dev-status")
				if e == nil {
					results[index] = body
				}
			}()
		}
	}
	wg.Wait()
	out := DevStatus{}
	for _, body := range results {
		if body != nil {
			mergeDevDetail(&out, body)
		}
	}
	dedupeDevStatus(&out)
	return out, nil
}
func (c *JiraClient) TransitionIssue(ctx context.Context, key, transitionID string) error {
	return c.writeJSON(ctx, "POST", c.issueURL(key)+"/transitions", map[string]any{"transition": map[string]any{"id": transitionID}}, "jira transition_issue "+key)
}
func (c *JiraClient) ListAssignable(ctx context.Context, key string) ([]JiraUser, error) {
	body, e := c.getJSON(ctx, c.t.base+"/rest/api/3/user/assignable/search", url.Values{"issueKey": {key}, "maxResults": {"50"}}, "jira list_assignable "+key, "jira list_assignable")
	if e != nil {
		return nil, e
	}
	values, _ := body.([]any)
	out := []JiraUser{}
	for _, v := range values {
		out = append(out, parseJiraUser(v))
	}
	return out, nil
}
func (c *JiraClient) AssignIssue(ctx context.Context, key, accountID string) error {
	return c.writeJSON(ctx, "PUT", c.issueURL(key)+"/assignee", map[string]any{"accountId": accountID}, "jira assign_issue "+key)
}
func (c *JiraClient) AttachmentBytes(ctx context.Context, id string) (string, []byte, error) {
	resp, e := c.t.send(ctx, "GET", c.t.base+"/rest/api/3/attachment/content/"+pathSeg(id), nil, nil, "jira attachment "+id)
	if e != nil {
		return "", nil, e
	}
	defer resp.Body.Close()
	mime, ok := issueHeaderText(resp.Header, "Content-Type")
	if !ok {
		mime = "application/octet-stream"
	}
	raw, e := io.ReadAll(resp.Body)
	if e != nil {
		return "", nil, core.Error{Kind: core.Upstream, Detail: "jira attachment read: " + e.Error()}
	}
	return mime, raw, nil
}
func (c *JiraClient) descriptionADF(ctx context.Context, key string) (any, error) {
	body, e := c.getJSON(ctx, c.issueURL(key), url.Values{"fields": {"description"}}, "jira description "+key, "jira description")
	if e != nil {
		return nil, e
	}
	return issueValueAt(body, "fields", "description"), nil
}
func (c *JiraClient) UpdateDescription(ctx context.Context, key, bodyMD string) error {
	current, e := c.descriptionADF(ctx, key)
	if e != nil {
		return e
	}
	lossy := ADFLossyNodes(current)
	if len(lossy) > 0 {
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("the description of %s contains content Otto can't preserve (%s); saving would delete it — edit the description in Jira instead", key, strings.Join(lossy, ", "))}
	}
	adf, e := MarkdownToADF(bodyMD)
	if e != nil {
		return e
	}
	return c.writeJSON(ctx, "PUT", c.issueURL(key), map[string]any{"fields": map[string]any{"description": adf}}, "jira update_description "+key)
}
func (c *JiraClient) Editmeta(ctx context.Context, key string) ([]EditableField, error) {
	body, e := c.getJSON(ctx, c.issueURL(key)+"/editmeta", nil, "jira editmeta "+key, "jira editmeta")
	if e != nil {
		return nil, e
	}
	return parseEditmeta(body), nil
}
func (c *JiraClient) UpdateFields(ctx context.Context, key string, fields any) error {
	return c.writeJSON(ctx, "PUT", c.issueURL(key), map[string]any{"fields": fields}, "jira update_fields "+key)
}
func (c *JiraClient) CreateIssue(ctx context.Context, projectKey, issueType, summary, descriptionMD string) (CreatedIssue, error) {
	adf, e := MarkdownToADF(descriptionMD)
	if e != nil {
		return CreatedIssue{}, e
	}
	resp, e := c.sendJSON(ctx, "POST", c.t.base+"/rest/api/3/issue", BuildCreateIssueBody(projectKey, issueType, summary, adf), "jira create_issue")
	if e != nil {
		return CreatedIssue{}, e
	}
	body, e := issueResponseJSON(resp, "jira create_issue")
	if e != nil {
		return CreatedIssue{}, e
	}
	key := issueStringAt(body, "key")
	return CreatedIssue{Key: key, URL: c.t.base + "/browse/" + key}, nil
}
func (c *JiraClient) ListIssueTypes(ctx context.Context, projectKey string) ([]string, error) {
	body, e := c.getJSON(ctx, c.t.base+"/rest/api/3/project/"+pathSeg(projectKey), nil, "jira list_issue_types "+projectKey, "jira list_issue_types")
	if e != nil {
		return nil, e
	}
	out := []string{}
	for _, v := range issueArrayAt(body, "issueTypes") {
		subtask, _ := issueValueAt(v, "subtask").(bool)
		if subtask {
			continue
		}
		if s := issueOptionalString(v, "name"); s != nil && *s != "" {
			out = append(out, *s)
		}
	}
	return out, nil
}
