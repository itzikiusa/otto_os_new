// Linear is SaaS-only; WithEndpoint mirrors the source private HTTP test seam.
package issues

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"io"
	"net/http"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"sort"
	"strings"
	"sync"
	"time"
)

const LinearGraphQL = "https://api.linear.app/graphql"
const linearBrief = "id identifier title url priority priorityLabel updatedAt state { name type } team { key name } assignee { name displayName } parent { identifier title }"
const linearFull = "id identifier title url description priority priorityLabel estimate createdAt updatedAt dueDate branchName state { id name type } team { id key name } assignee { id name displayName avatarUrl } creator { id name displayName avatarUrl } parent { identifier title state { name } } children(first: 50) { nodes { identifier title state { name } } } labels(first: 50) { nodes { name } } project { name } cycle { number name } projectMilestone { name } relations(first: 50) { nodes { type relatedIssue { identifier title state { name } } } } inverseRelations(first: 50) { nodes { type issue { identifier title state { name } } } } attachments(first: 50) { nodes { id title subtitle url sourceType updatedAt metadata } } history(first: 50) { nodes { createdAt actor { name displayName } fromState { name } toState { name } fromAssignee { name } toAssignee { name } fromPriority toPriority fromTitle toTitle } }"

type LinearClient struct {
	endpoint, auth string
	http           *http.Client
}

func NewLinearClient(token string) *LinearClient {
	return NewLinearClientWithEndpoint(LinearGraphQL, token)
}
func NewLinearClientWithEndpoint(endpoint, token string) *LinearClient {
	return &LinearClient{endpoint, linearAuthValue(token), cachedIssueClient("linear\x00https://api.linear.app")}
}
func linearObject(pairs ...any) *orderedjson.Object {
	o := orderedjson.New()
	for i := 0; i < len(pairs); i += 2 {
		o.Set(pairs[i].(string), pairs[i+1])
	}
	return o
}
func adfIsObject(v any) bool {
	switch v.(type) {
	case *orderedjson.Object, map[string]any, ADFDocument:
		return true
	}
	return false
}
func (c *LinearClient) gql(ctx context.Context, what, query string, variables any) (any, error) {
	raw, e := orderedjson.Marshal(linearObject("query", query, "variables", variables))
	if e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "linear " + what + " request: " + e.Error()}
	}
	req, e := newIssueRequest(ctx, "POST", c.endpoint, bytes.NewReader(raw))
	if e == nil {
		req.Header.Set("Authorization", c.auth)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
	}
	var resp *http.Response
	if e == nil {
		resp, e = c.http.Do(req)
	}
	if e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "linear " + what + " request: " + e.Error()}
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(resp.Body)
	if e != nil {
		b = nil
	}
	text := issueLossyText(b)
	body, _ := issueJSON([]byte(text))
	if errs := issueArrayAt(body, "errors"); len(errs) > 0 {
		return nil, linearMapError(what, resp.StatusCode, errs[0])
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		r := []rune(text)
		if len(r) > 400 {
			text = string(r[:400]) + "…"
		}
		return nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("linear %s failed (%s): %s", what, issueStatus(resp.StatusCode), text)}
	}
	data, ok := issueObjectGet(body, "data")
	if !ok || data == nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "linear " + what + ": response had no data"}
	}
	return data, nil
}

type linearWalk struct {
	cursors map[uint32]string
	touched time.Time
}

var linearWalks = struct {
	sync.Mutex
	entries map[[32]byte]*linearWalk
}{entries: map[[32]byte]*linearWalk{}}

func withLinearWalks(f func(map[[32]byte]*linearWalk)) {
	linearWalks.Lock()
	defer linearWalks.Unlock()
	now := time.Now()
	for k, w := range linearWalks.entries {
		if now.Sub(w.touched) >= 600*time.Second {
			delete(linearWalks.entries, k)
		}
	}
	for len(linearWalks.entries) > 32 {
		var oldest [32]byte
		var t time.Time
		for k, w := range linearWalks.entries {
			if t.IsZero() || w.touched.Before(t) {
				oldest, t = k, w.touched
			}
		}
		delete(linearWalks.entries, oldest)
	}
	f(linearWalks.entries)
}
func (c *LinearClient) window(ctx context.Context, what, query string, vars *orderedjson.Object, start, limit uint32, pick string) ([]any, error) {
	if limit < 1 {
		limit = 1
	}
	if limit > 100 {
		limit = 100
	}
	key := sha256.Sum256([]byte(issueCompactValue([]any{c.auth, query, vars})))
	offset := uint32(0)
	var cursor any
	withLinearWalks(func(w map[[32]byte]*linearWalk) {
		if start == 0 {
			delete(w, key)
			return
		}
		if walk := w[key]; walk != nil {
			for at, c := range walk.cursors {
				if at <= start && (cursor == nil || at > offset) {
					offset, cursor = at, c
				}
			}
		}
	})
	for call := 0; call < 10; call++ {
		skipping := offset < start
		first := limit
		if skipping {
			first = start - offset
			if first > 100 {
				first = 100
			}
		}
		v := orderedjson.Clone(vars).(*orderedjson.Object)
		v.Set("first", first)
		v.Set("after", cursor)
		data, e := c.gql(ctx, what, query, v)
		if e != nil {
			return nil, e
		}
		conn := issueValueAt(data, pick)
		nodes := issueArrayAt(conn, "nodes")
		if nodes == nil {
			nodes = []any{}
		}
		hasNext, _ := issueValueAt(conn, "pageInfo", "hasNextPage").(bool)
		end := issueOptionalString(conn, "pageInfo", "endCursor")
		got := uint32(len(nodes))
		if hasNext && got > 0 && end != nil {
			withLinearWalks(func(w map[[32]byte]*linearWalk) {
				walk := w[key]
				if walk == nil {
					walk = &linearWalk{cursors: map[uint32]string{}}
					w[key] = walk
				}
				walk.cursors[offset+got] = *end
				walk.touched = time.Now()
			})
		}
		if !skipping {
			return nodes, nil
		}
		if !hasNext || got == 0 {
			return []any{}, nil
		}
		offset += got
		cursor = nil
		if end != nil {
			cursor = *end
		}
	}
	return nil, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("linear %s: offset %d is too far from the last loaded page — run the search again from the start", what, start)}
}
func (c *LinearClient) ListProjectsPaged(ctx context.Context) ([]IssueProject, bool, error) {
	d, e := c.gql(ctx, "teams", "query { teams(first: 100) { nodes { key name } pageInfo { hasNextPage } } }", linearObject())
	if e != nil {
		return nil, false, e
	}
	out := []IssueProject{}
	for _, t := range issueArrayAt(d, "teams", "nodes") {
		out = append(out, IssueProject{Key: issueStringAt(t, "key"), Name: issueStringAt(t, "name")})
	}
	lower := cases.Lower(language.Und)
	sort.SliceStable(out, func(i, j int) bool { return lower.String(out[i].Name) < lower.String(out[j].Name) })
	more, _ := issueValueAt(d, "teams", "pageInfo", "hasNextPage").(bool)
	return out, more, nil
}
func (c *LinearClient) Search(ctx context.Context, q string, team *string, start, limit uint32) ([]IssueSummary, error) {
	q = strings.TrimSpace(q)
	var tf any
	if team != nil {
		tf = linearObject("team", linearObject("key", linearObject("eq", *team)))
	}
	if q == "" {
		var filter any = linearObject("assignee", linearObject("isMe", linearObject("eq", true)))
		if tf != nil {
			filter = linearObject("and", []any{filter, tf})
		}
		return c.searchFilterValue(ctx, filter, start, limit)
	}
	id := ""
	digits := q != ""
	for _, ch := range q {
		if ch < '0' || ch > '9' {
			digits = false
		}
	}
	if team != nil && digits {
		id = *team + "-" + q
	} else if upper := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r - 32
		}
		return r
	}, q); IsIssueKey(upper) {
		id = upper
	}
	if id != "" {
		if start > 0 {
			return []IssueSummary{}, nil
		}
		d, e := c.gql(ctx, "issue", "query($id: String!) { issue(id: $id) { "+linearBrief+" } }", linearObject("id", id))
		if e == nil {
			v, pe := linearPresent(issueValueAt(d, "issue"), id)
			if pe == nil {
				return []IssueSummary{linearSummary(v)}, nil
			}
			e = pe
		}
		if ce, ok := e.(core.Error); !ok || ce.Kind != core.NotFound {
			return nil, e
		}
	}
	query := "query($term: String!, $filter: IssueFilter, $first: Int, $after: String) { searchIssues(term: $term, filter: $filter, first: $first, after: $after) { nodes { " + linearBrief + " } pageInfo { hasNextPage endCursor } } }"
	nodes, e := c.window(ctx, "search", query, linearObject("term", q, "filter", tf), start, limit, "searchIssues")
	if e != nil {
		return nil, e
	}
	return linearSummaries(nodes), nil
}
func linearSummaries(nodes []any) []IssueSummary {
	out := []IssueSummary{}
	for _, n := range nodes {
		out = append(out, linearSummary(n))
	}
	return out
}
func (c *LinearClient) SearchFilter(ctx context.Context, filter string, start, limit uint32) ([]IssueSummary, error) {
	v, e := parseLinearFilter(filter)
	if e != nil {
		return nil, e
	}
	return c.searchFilterValue(ctx, v, start, limit)
}
func (c *LinearClient) searchFilterValue(ctx context.Context, filter any, start, limit uint32) ([]IssueSummary, error) {
	query := "query($filter: IssueFilter, $first: Int, $after: String) { issues(filter: $filter, first: $first, after: $after, orderBy: updatedAt) { nodes { " + linearBrief + " } pageInfo { hasNextPage endCursor } } }"
	nodes, e := c.window(ctx, "issues", query, linearObject("filter", filter), start, limit, "issues")
	if e != nil {
		return nil, e
	}
	return linearSummaries(nodes), nil
}
func (c *LinearClient) MyWork(ctx context.Context) ([]MyWorkIssue, error) {
	query := `query { viewer { assignedIssues(first: 100, orderBy: updatedAt, filter: { state: { type: { nin: ["completed", "canceled"] } } }) { nodes { ` + linearBrief + ` } } } }`
	d, e := c.gql(ctx, "my-work", query, linearObject())
	if e != nil {
		return nil, e
	}
	out := []MyWorkIssue{}
	for _, v := range issueArrayAt(d, "viewer", "assignedIssues", "nodes") {
		out = append(out, linearMyWork(v))
	}
	return out, nil
}
func (c *LinearClient) GetIssue(ctx context.Context, key string) (IssueDetail, error) {
	d, e := c.gql(ctx, "issue", "query($id: String!) { issue(id: $id) { identifier title url description state { name } assignee { name displayName } parent { identifier } } }", linearObject("id", key))
	if e != nil {
		return IssueDetail{}, e
	}
	v, e := linearPresent(issueValueAt(d, "issue"), key)
	if e != nil {
		return IssueDetail{}, e
	}
	assignee := ""
	if a := linearUserName(issueValueAt(v, "assignee")); a != nil {
		assignee = *a
	}
	return IssueDetail{Key: issueStringAt(v, "identifier"), Summary: issueStringAt(v, "title"), Status: issueStringAt(v, "state", "name"), IssueType: linearIssueType(v), URL: issueStringAt(v, "url"), Description: issueStringAt(v, "description"), Assignee: assignee}, nil
}
func (c *LinearClient) GetIssueFull(ctx context.Context, key string) (IssueFull, error) {
	d, e := c.gql(ctx, "issue", "query($id: String!) { issue(id: $id) { "+linearFull+" } }", linearObject("id", key))
	if e != nil {
		return IssueFull{}, e
	}
	v, e := linearPresent(issueValueAt(d, "issue"), key)
	if e != nil {
		return IssueFull{}, e
	}
	out := ParseLinearIssueFull(v)
	out.Comments, e = c.ListComments(ctx, key)
	return out, e
}
func (c *LinearClient) ListComments(ctx context.Context, key string) ([]IssueComment, error) {
	query := "query($id: String!, $after: String) { issue(id: $id) { comments(first: 100, after: $after) { nodes { id body createdAt user { name displayName } botActor { name } } pageInfo { hasNextPage endCursor } } } }"
	out := []IssueComment{}
	var after any
	for page := 0; page < 20; page++ {
		d, e := c.gql(ctx, "comments", query, linearObject("id", key, "after", after))
		if e != nil {
			return nil, e
		}
		issue, e := linearPresent(issueValueAt(d, "issue"), key)
		if e != nil {
			return nil, e
		}
		conn := issueValueAt(issue, "comments")
		for _, v := range issueArrayAt(conn, "nodes") {
			out = append(out, linearComment(v))
		}
		more, _ := issueValueAt(conn, "pageInfo", "hasNextPage").(bool)
		end := issueOptionalString(conn, "pageInfo", "endCursor")
		if !more || end == nil {
			break
		}
		after = *end
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created < out[j].Created })
	return out, nil
}
func (c *LinearClient) ListCommentsSince(ctx context.Context, key, since string) ([]IssueComment, error) {
	all, e := c.ListComments(ctx, key)
	if e != nil {
		return nil, e
	}
	out := []IssueComment{}
	for _, v := range all {
		if v.Created >= since {
			out = append(out, v)
		}
	}
	return out, nil
}
func (c *LinearClient) issueUUID(ctx context.Context, key string) (string, error) {
	d, e := c.gql(ctx, "issue", "query($id: String!) { issue(id: $id) { id } }", linearObject("id", key))
	if e != nil {
		return "", e
	}
	v, e := linearPresent(issueValueAt(d, "issue"), key)
	return issueStringAt(v, "id"), e
}
func (c *LinearClient) AddComment(ctx context.Context, key, body string) (CommentRef, error) {
	id, e := c.issueUUID(ctx, key)
	if e != nil {
		return CommentRef{}, e
	}
	d, e := c.gql(ctx, "comment", "mutation($input: CommentCreateInput!) { commentCreate(input: $input) { success comment { id url } } }", linearObject("input", linearObject("issueId", id, "body", body)))
	if e != nil {
		return CommentRef{}, e
	}
	p := issueValueAt(d, "commentCreate")
	if e = linearMutationOK("comment", p); e != nil {
		return CommentRef{}, e
	}
	return CommentRef{ID: issueStringAt(p, "comment", "id"), URL: issueOptionalString(p, "comment", "url")}, nil
}
func (c *LinearClient) ListTransitions(ctx context.Context, key string) ([]JiraTransition, error) {
	d, e := c.gql(ctx, "states", "query($id: String!) { issue(id: $id) { state { id } team { states(first: 100) { nodes { id name type position } } } } }", linearObject("id", key))
	if e != nil {
		return nil, e
	}
	v, e := linearPresent(issueValueAt(d, "issue"), key)
	if e != nil {
		return nil, e
	}
	return linearTransitions(v), nil
}
func (c *LinearClient) ListAssignable(ctx context.Context, key string) ([]JiraUser, error) {
	d, e := c.gql(ctx, "members", "query($id: String!) { issue(id: $id) { team { members(first: 250) { nodes { id name displayName avatarUrl active } } } } }", linearObject("id", key))
	if e != nil {
		return nil, e
	}
	v, e := linearPresent(issueValueAt(d, "issue"), key)
	if e != nil {
		return nil, e
	}
	out := []JiraUser{}
	for _, u := range issueArrayAt(v, "team", "members", "nodes") {
		if active, ok := issueValueAt(u, "active").(bool); ok && !active {
			continue
		}
		if user := linearUser(u); user != nil {
			out = append(out, *user)
		}
	}
	return out, nil
}
func (c *LinearClient) updateIssue(ctx context.Context, key string, input any) error {
	d, e := c.gql(ctx, "update", "mutation($id: String!, $input: IssueUpdateInput!) { issueUpdate(id: $id, input: $input) { success } }", linearObject("id", key, "input", input))
	if e != nil {
		return e
	}
	return linearMutationOK("update", issueValueAt(d, "issueUpdate"))
}
func (c *LinearClient) TransitionIssue(ctx context.Context, key, stateID string) error {
	return c.updateIssue(ctx, key, linearObject("stateId", stateID))
}
func (c *LinearClient) AssignIssue(ctx context.Context, key, userID string) error {
	var assignee any
	id := strings.TrimSpace(userID)
	if id != "" && id != "-1" {
		assignee = id
	}
	return c.updateIssue(ctx, key, linearObject("assigneeId", assignee))
}
func (c *LinearClient) UpdateDescription(ctx context.Context, key, body string) error {
	return c.updateIssue(ctx, key, linearObject("description", body))
}
func (c *LinearClient) teamLabels(ctx context.Context, key string) ([][2]string, error) {
	d, e := c.gql(ctx, "labels", "query($key: String!) { issueLabels(first: 250, filter: { or: [{ team: { null: true } }, { team: { key: { eq: $key } } }] }) { nodes { id name isGroup team { key } } } }", linearObject("key", key))
	if e != nil {
		return nil, e
	}
	out := [][2]string{}
	for _, v := range issueArrayAt(d, "issueLabels", "nodes") {
		if b, _ := issueValueAt(v, "isGroup").(bool); b {
			continue
		}
		if issueValueAt(v, "team") != nil {
			team := issueOptionalString(v, "team", "key")
			if team == nil || *team != key {
				continue
			}
		}
		out = append(out, [2]string{issueStringAt(v, "id"), issueStringAt(v, "name")})
	}
	return out, nil
}
func (c *LinearClient) ListIssueTypes(ctx context.Context, key string) ([]string, error) {
	labels, e := c.teamLabels(ctx, key)
	if e != nil {
		return nil, e
	}
	names := []string{}
	for _, l := range labels {
		names = append(names, l[1])
	}
	lower := cases.Lower(language.Und)
	sort.SliceStable(names, func(i, j int) bool { return lower.String(names[i]) < lower.String(names[j]) })
	out := []string{GenericIssueType}
	for i, n := range names {
		if i == 0 || n != names[i-1] {
			out = append(out, n)
		}
	}
	return out, nil
}
func (c *LinearClient) CreateIssue(ctx context.Context, teamKey, issueType, summary, description string) (CreatedIssue, error) {
	d, e := c.gql(ctx, "team", "query($key: String!) { teams(filter: { key: { eq: $key } }, first: 1) { nodes { id } } }", linearObject("key", teamKey))
	if e != nil {
		return CreatedIssue{}, e
	}
	nodes := issueArrayAt(d, "teams", "nodes")
	var id *string
	if len(nodes) > 0 {
		id = issueOptionalString(nodes[0], "id")
	}
	if id == nil {
		return CreatedIssue{}, core.Error{Kind: core.NotFound, Detail: "Linear team " + teamKey}
	}
	input := linearObject("teamId", *id, "title", summary, "description", description)
	wanted := strings.TrimSpace(issueType)
	if wanted != "" && asciiLower(wanted) != asciiLower(GenericIssueType) {
		labels, _ := c.teamLabels(ctx, teamKey)
		for _, l := range labels {
			if asciiLower(l[1]) == asciiLower(wanted) {
				input.Set("labelIds", []any{l[0]})
				break
			}
		}
	}
	d, e = c.gql(ctx, "create", "mutation($input: IssueCreateInput!) { issueCreate(input: $input) { success issue { identifier url } } }", linearObject("input", input))
	if e != nil {
		return CreatedIssue{}, e
	}
	payload := issueValueAt(d, "issueCreate")
	if e = linearMutationOK("create", payload); e != nil {
		return CreatedIssue{}, e
	}
	return CreatedIssue{Key: issueStringAt(payload, "issue", "identifier"), URL: issueStringAt(payload, "issue", "url")}, nil
}
func (c *LinearClient) DevStatus(ctx context.Context, key string) (DevStatus, error) {
	d, e := c.gql(ctx, "attachments", "query($id: String!) { issue(id: $id) { attachments(first: 50) { nodes { id title subtitle url sourceType updatedAt metadata } } } }", linearObject("id", key))
	if e != nil {
		return DevStatus{}, e
	}
	v, e := linearPresent(issueValueAt(d, "issue"), key)
	if e != nil {
		return DevStatus{}, e
	}
	return DevStatus{Branches: []DevBranch{}, Commits: []DevCommit{}, PullRequests: linearPRs(issueValueAt(v, "attachments"))}, nil
}
