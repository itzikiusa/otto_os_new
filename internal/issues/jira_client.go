package issues

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type JiraClient struct{ t *atlassianTransport }

func NewJiraClient(base, email, token string) *JiraClient {
	return &JiraClient{newAtlassianTransport("jira", strings.TrimRight(base, "/"), email, token)}
}
func (c *JiraClient) rawGET(ctx context.Context, target string, query url.Values, what string) (*http.Response, error) {
	return c.t.sendRaw(ctx, "GET", issueQuery(target, query), nil, http.Header{"Accept": {"application/json"}}, what)
}
func (c *JiraClient) getJSON(ctx context.Context, target string, query url.Values, what, parseWhat string) (any, error) {
	resp, e := c.rawGET(ctx, target, query, what)
	if e != nil {
		return nil, e
	}
	resp, e = c.t.check(resp, what)
	if e != nil {
		return nil, e
	}
	return issueResponseJSON(resp, parseWhat)
}
func (c *JiraClient) ListProjects(ctx context.Context) ([]IssueProject, error) {
	items, _, e := c.ListProjectsPaged(ctx)
	return items, e
}
func (c *JiraClient) ListProjectsPaged(ctx context.Context) ([]IssueProject, bool, error) {
	all := []any{}
	startAt := 0
	complete := false
	for pageNo := 0; pageNo < 20; pageNo++ {
		resp, e := c.rawGET(ctx, c.t.base+"/rest/api/3/project/search", url.Values{"maxResults": {"100"}, "orderBy": {"name"}, "startAt": {strconv.Itoa(startAt)}}, "jira project/search")
		if e != nil {
			return nil, false, e
		}
		if pageNo == 0 && resp.StatusCode == 404 {
			resp.Body.Close()
			fallback, e := c.rawGET(ctx, c.t.base+"/rest/api/3/project", url.Values{"orderBy": {"name"}}, "jira project list fallback")
			if e != nil {
				return nil, false, e
			}
			fallback, e = c.t.check(fallback, "jira project list")
			if e != nil {
				return nil, false, e
			}
			body, e := issueResponseJSON(fallback, "jira project list")
			if e != nil {
				return nil, false, e
			}
			all, _ = body.([]any)
			complete = true
			break
		}
		resp, e = c.t.check(resp, "jira project list")
		if e != nil {
			return nil, false, e
		}
		body, e := issueResponseJSON(resp, "jira project list")
		if e != nil {
			return nil, false, e
		}
		page, _ := issueValueAt(body, "values").([]any)
		got := len(page)
		all = append(all, page...)
		startAt += got
		last, ok := issueValueAt(body, "isLast").(bool)
		if !ok {
			if total, ok := adfUint(issueValueAt(body, "total")); ok {
				last = uint64(startAt) >= total
			} else {
				last = got < 100
			}
		}
		if got == 0 || last {
			complete = true
			break
		}
	}
	if !complete {
		slog.Warn("jira: project list TRUNCATED at the page cap — later projects are not shown", "pages", 20, "fetched", len(all))
	}
	out := []IssueProject{}
	for _, p := range all {
		key := issueStringAt(p, "key")
		if key != "" {
			out = append(out, IssueProject{Key: key, Name: issueStringAt(p, "name")})
		}
	}
	return out, !complete, nil
}
func (c *JiraClient) Search(ctx context.Context, q string, project *string, start uint32) ([]IssueSummary, error) {
	return c.SearchJQL(ctx, BuildJQL(q, project), start)
}
func (c *JiraClient) SearchJQL(ctx context.Context, jql string, start uint32) ([]IssueSummary, error) {
	return c.SearchJQLWindow(ctx, jql, start, jqlWindow)
}
func (c *JiraClient) SearchJQLWindow(ctx context.Context, jql string, start, window uint32) ([]IssueSummary, error) {
	window = max(1, min(window, jqlPage))
	key := jqlWalkKey(c.t.base, c.t.authHeader, jql)
	type resume struct {
		offset uint32
		token  *string
	}
	r := withJQLWalks(func(walks map[[32]byte]*jqlWalk) resume {
		if start == 0 {
			delete(walks, key)
			return resume{}
		}
		if w := walks[key]; w != nil {
			o, t := w.resume(start)
			return resume{o, t}
		}
		return resume{}
	})
	offset, token := r.offset, r.token
	end := uint32(min(uint64(start)+uint64(window), uint64(^uint32(0))))
	out := []IssueSummary{}
	for pageNo := 0; pageNo < 10; pageNo++ {
		type cached struct {
			issues []IssueSummary
			next   *string
			ok     bool
		}
		hit := withJQLWalks(func(walks map[[32]byte]*jqlWalk) cached {
			if w := walks[key]; w != nil {
				i, n, ok := w.cachedPage(offset)
				return cached{i, n, ok}
			}
			return cached{}
		})
		issues, next := hit.issues, hit.next
		if !hit.ok {
			query := url.Values{"jql": {jql}, "maxResults": {"100"}, "fields": {summaryFields}}
			if token != nil {
				query.Set("nextPageToken", *token)
			}
			resp, e := c.rawGET(ctx, c.t.base+"/rest/api/3/search/jql", query, "jira search")
			if e != nil {
				return nil, e
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				if token == nil && newSearchUnavailable(resp.StatusCode) {
					resp.Body.Close()
					return c.searchJQLClassic(ctx, jql, start, window, summaryFields)
				}
				return nil, c.t.fail(resp, "jira search")
			}
			body, e := issueResponseJSON(resp, "jira search")
			if e != nil {
				return nil, e
			}
			issues = c.parseIssueSummaries(body)
			next = issueOptionalString(body, "nextPageToken")
			withJQLWalks(func(walks map[[32]byte]*jqlWalk) bool {
				w := walks[key]
				if w == nil {
					w = newJQLWalk()
					walks[key] = w
				}
				w.record(offset, issues, next)
				return true
			})
		}
		n := uint32(len(issues))
		for i, issue := range issues {
			at := offset + uint32(i)
			if at >= start && at < end {
				out = append(out, issue)
			}
		}
		offset += n
		token = next
		if offset >= end || token == nil || n == 0 {
			break
		}
	}
	if len(out) == 0 && start > 0 && offset < start && token != nil {
		return nil, invalid("result window expired — refine the search or start it again")
	}
	return out, nil
}
func (c *JiraClient) searchJQLClassic(ctx context.Context, jql string, start, window uint32, fields string) ([]IssueSummary, error) {
	body, e := c.getJSON(ctx, c.t.base+"/rest/api/3/search", url.Values{"jql": {jql}, "maxResults": {strconv.FormatUint(uint64(window), 10)}, "startAt": {strconv.FormatUint(uint64(start), 10)}, "fields": {fields}}, "jira search", "jira search")
	if e != nil {
		return nil, e
	}
	return c.parseIssueSummaries(body), nil
}
func issueOptionalString(body any, path ...string) *string {
	if s, ok := issueValueAt(body, path...).(string); ok {
		return &s
	}
	return nil
}
func (c *JiraClient) parseIssueSummaries(body any) []IssueSummary {
	items, _ := issueValueAt(body, "issues").([]any)
	out := []IssueSummary{}
	for _, item := range items {
		key := issueStringAt(item, "key")
		fields := issueValueAt(item, "fields")
		textAt := func(path ...string) *string {
			s := issueOptionalString(fields, path...)
			if s != nil && *s == "" {
				return nil
			}
			return s
		}
		fix := []string{}
		versions, _ := issueValueAt(fields, "fixVersions").([]any)
		for _, v := range versions {
			if name := issueOptionalString(v, "name"); name != nil {
				fix = append(fix, *name)
			}
		}
		out = append(out, IssueSummary{Key: key, Summary: issueStringAt(fields, "summary"), Status: issueStringAt(fields, "status", "name"), IssueType: issueStringAt(fields, "issuetype", "name"), URL: c.t.base + "/browse/" + key, ParentKey: textAt("parent", "key"), Assignee: textAt("assignee", "displayName"), FixVersions: fix, Updated: textAt("updated")})
	}
	return out
}
func (c *JiraClient) MyWork(ctx context.Context) ([]MyWorkIssue, error) {
	const jql = "assignee = currentUser() AND statusCategory != Done ORDER BY updated DESC"
	const fields = "summary,status,issuetype,parent,project,priority,updated"
	query := url.Values{"jql": {jql}, "maxResults": {"100"}, "fields": {fields}}
	resp, e := c.rawGET(ctx, c.t.base+"/rest/api/3/search/jql", query, "jira my-work")
	if e != nil {
		return nil, e
	}
	var body any
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		body, e = issueResponseJSON(resp, "jira my-work")
	} else if !newSearchUnavailable(resp.StatusCode) {
		return nil, c.t.fail(resp, "jira my-work search")
	} else {
		resp.Body.Close()
		query.Set("startAt", "0")
		body, e = c.getJSON(ctx, c.t.base+"/rest/api/3/search", query, "jira my-work search", "jira my-work")
	}
	if e != nil {
		return nil, e
	}
	return c.parseMyWork(body), nil
}
func (c *JiraClient) parseMyWork(body any) []MyWorkIssue {
	items, _ := issueValueAt(body, "issues").([]any)
	out := []MyWorkIssue{}
	for _, item := range items {
		key := issueOptionalString(item, "key")
		if key == nil {
			continue
		}
		f := issueValueAt(item, "fields")
		out = append(out, MyWorkIssue{Key: *key, Summary: issueStringAt(f, "summary"), Status: issueStringAt(f, "status", "name"), IssueType: issueStringAt(f, "issuetype", "name"), URL: c.t.base + "/browse/" + *key, ProjectKey: issueStringAt(f, "project", "key"), ProjectName: issueStringAt(f, "project", "name"), ParentKey: issueOptionalString(f, "parent", "key"), ParentSummary: issueOptionalString(f, "parent", "fields", "summary"), ParentType: issueOptionalString(f, "parent", "fields", "issuetype", "name"), Priority: issueOptionalString(f, "priority", "name"), UpdatedAt: issueOptionalString(f, "updated")})
	}
	return out
}
func (c *JiraClient) ListTransitions(ctx context.Context, key string) ([]JiraTransition, error) {
	body, e := c.getJSON(ctx, c.t.base+"/rest/api/3/issue/"+pathSeg(key)+"/transitions", nil, "jira list_transitions "+key, "jira list_transitions")
	if e != nil {
		return nil, e
	}
	return parseTransitions(body), nil
}
func parseTransitions(body any) []JiraTransition {
	values, _ := issueValueAt(body, "transitions").([]any)
	out := []JiraTransition{}
	for _, v := range values {
		id := issueOptionalString(v, "id")
		if id == nil {
			continue
		}
		out = append(out, JiraTransition{ID: *id, Name: issueStringAt(v, "name"), ToStatus: issueStringAt(v, "to", "name")})
	}
	return out
}
