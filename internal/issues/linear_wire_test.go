package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"reflect"
	"strings"
	"sync"
	"testing"
)

type linearSeen struct {
	query string
	vars  any
}
type linearStub struct {
	s    *httptest.Server
	mu   sync.Mutex
	seen []linearSeen
}

func newLinearStub(t *testing.T, reply func(string, any) (int, any)) *linearStub {
	t.Helper()
	s := &linearStub{}
	s.s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string          `json:"query"`
			Variables json.RawMessage `json:"variables"`
		}
		if e := json.NewDecoder(r.Body).Decode(&req); e != nil {
			t.Error(e)
		}
		vars, e := issueJSON(req.Variables)
		if e != nil {
			t.Error(e)
		}
		s.mu.Lock()
		s.seen = append(s.seen, linearSeen{req.Query, vars})
		s.mu.Unlock()
		status, body := reply(req.Query, vars)
		w.WriteHeader(status)
		if text, ok := body.(string); ok {
			fmt.Fprint(w, text)
		} else {
			_ = json.NewEncoder(w).Encode(body)
		}
	}))
	t.Cleanup(s.s.Close)
	return s
}
func (s *linearStub) calls(needle string) []linearSeen {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []linearSeen{}
	for _, v := range s.seen {
		if strings.Contains(v.query, needle) {
			out = append(out, v)
		}
	}
	return out
}
func linearOK(v any) (int, any) { return 200, map[string]any{"data": v} }
func linearNode(n int) any {
	return map[string]any{"id": fmt.Sprintf("uuid-%d", n), "identifier": fmt.Sprintf("ENG-%d", n), "title": fmt.Sprintf("issue %d", n), "url": fmt.Sprintf("https://linear.app/acme/issue/ENG-%d", n), "priority": 0, "priorityLabel": "No priority", "updatedAt": "2026-10-01T00:00:00.000Z", "state": map[string]any{"name": "Todo", "type": "unstarted"}, "team": map[string]any{"key": "ENG", "name": "Engineering"}, "assignee": nil, "parent": nil}
}
func linearPage(v any, total int) any {
	start := 0
	if p := issueOptionalString(v, "after"); p != nil {
		fmt.Sscanf(*p, "c%d", &start)
	}
	first, _ := adfUint(issueValueAt(v, "first"))
	end := start + int(first)
	if total >= 0 && end > total {
		end = total
	}
	nodes := []any{}
	for i := start; i < end; i++ {
		nodes = append(nodes, linearNode(i))
	}
	return map[string]any{"nodes": nodes, "pageInfo": map[string]any{"hasNextPage": total < 0 || end < total, "endCursor": fmt.Sprintf("c%d", end)}}
}
func linearKeys(a []IssueSummary) []string {
	out := []string{}
	for _, v := range a {
		out = append(out, v.Key)
	}
	return out
}
func linearKeyRange(a, b int) []string {
	out := []string{}
	for i := a; i < b; i++ {
		out = append(out, fmt.Sprintf("ENG-%d", i))
	}
	return out
}
func TestSourceLinearOffsetPagination(t *testing.T) {
	ctx := context.Background()
	s := newLinearStub(t, func(q string, v any) (int, any) {
		if !strings.Contains(q, "issues(filter:") {
			t.Error(q)
		}
		return linearOK(map[string]any{"issues": linearPage(v, 250)})
	})
	c := NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_walk")
	f := `{"team":{"key":{"eq":"ENG"}}}`
	for _, p := range [][3]uint32{{0, 25, 25}, {25, 25, 50}, {60, 25, 85}, {225, 50, 250}, {400, 25, 400}} {
		got, e := c.SearchFilter(ctx, f, p[0], p[1])
		if e != nil || !reflect.DeepEqual(linearKeys(got), linearKeyRange(int(p[0]), int(p[2]))) {
			t.Fatal(p, got, e)
		}
		if p[0] == 25 {
			calls := s.calls("")
			if len(calls) != 2 || issueValueAt(calls[0].vars, "after") != nil || issueValueString(issueValueAt(calls[0].vars, "first")) != "25" || issueStringAt(calls[1].vars, "after") != "c25" || issueCompactValue(issueValueAt(calls[1].vars, "filter")) != f {
				t.Fatal(calls)
			}
		}
		if p[0] == 60 {
			calls := s.calls("")[2:]
			if len(calls) != 2 || issueStringAt(calls[0].vars, "after") != "c50" || issueValueString(issueValueAt(calls[0].vars, "first")) != "10" || issueStringAt(calls[1].vars, "after") != "c60" || issueValueString(issueValueAt(calls[1].vars, "first")) != "25" {
				t.Fatal(calls)
			}
		}
	}
	s = newLinearStub(t, func(_ string, v any) (int, any) { return linearOK(map[string]any{"issues": linearPage(v, 500)}) })
	c = NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_reset")
	for _, at := range []uint32{0, 50, 0} {
		if _, e := c.SearchFilter(ctx, f, at, 50); e != nil {
			t.Fatal(e)
		}
	}
	n := len(s.calls(""))
	got, e := c.SearchFilter(ctx, f, 100, 50)
	calls := s.calls("")[n:]
	if e != nil || !reflect.DeepEqual(linearKeys(got), linearKeyRange(100, 150)) || len(calls) != 2 || issueStringAt(calls[0].vars, "after") != "c50" || issueStringAt(calls[1].vars, "after") != "c100" {
		t.Fatal(got, e, calls)
	}
}
func TestSourceLinearClampMalformedFilter(t *testing.T) {
	s := newLinearStub(t, func(_ string, v any) (int, any) { return linearOK(map[string]any{"issues": linearPage(v, 10)}) })
	c := NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_clamp")
	for i, f := range []string{"{}", `{"a":{}}`} {
		limit := uint32(5000)
		if i == 1 {
			limit = 0
		}
		if _, e := c.SearchFilter(context.Background(), f, 0, limit); e != nil {
			t.Fatal(e)
		}
	}
	calls := s.calls("")
	if issueValueString(issueValueAt(calls[0].vars, "first")) != "100" || issueValueString(issueValueAt(calls[1].vars, "first")) != "1" {
		t.Fatal(calls)
	}
	for _, bad := range []string{"project = ENG", "[1,2]", ""} {
		_, e := c.SearchFilter(context.Background(), bad, 0, 25)
		var ce core.Error
		if !errors.As(e, &ce) || ce.Kind != core.Invalid || !strings.Contains(ce.Detail, "IssueFilter") {
			t.Fatal(e)
		}
	}
	if len(s.calls("")) != 2 {
		t.Fatal(s.calls(""))
	}
}
func TestSourceLinearSearchRouting(t *testing.T) {
	ctx := context.Background()
	s := newLinearStub(t, func(q string, v any) (int, any) {
		if strings.Contains(q, "issue(id:") {
			switch issueStringAt(v, "id") {
			case "ENG-12":
				return linearOK(map[string]any{"issue": linearNode(12)})
			case "ENG-7":
				return linearOK(map[string]any{"issue": linearNode(7)})
			}
			return linearOK(map[string]any{"issue": nil})
		}
		if !strings.Contains(q, "searchIssues") {
			t.Error(q)
		}
		return linearOK(map[string]any{"searchIssues": linearPage(v, 3)})
	})
	c := NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_search")
	got, e := c.Search(ctx, " eng-12 ", nil, 0, 25)
	if e != nil || !reflect.DeepEqual(linearKeys(got), []string{"ENG-12"}) || issueStringAt(s.calls("issue(id:")[0].vars, "id") != "ENG-12" || len(s.calls("searchIssues")) != 0 {
		t.Fatal(got, e)
	}
	team := "ENG"
	got, e = c.Search(ctx, "7", &team, 0, 25)
	if e != nil || !reflect.DeepEqual(linearKeys(got), []string{"ENG-7"}) {
		t.Fatal(got, e)
	}
	got, e = c.Search(ctx, "ABC-999", nil, 0, 25)
	if e != nil || len(got) != 3 || issueStringAt(s.calls("searchIssues")[0].vars, "term") != "ABC-999" {
		t.Fatal(got, e)
	}
	n := len(s.calls(""))
	got, e = c.Search(ctx, "ENG-12", nil, 25, 25)
	if e != nil || len(got) != 0 || len(s.calls("")) != n {
		t.Fatal(got, e)
	}
	team = "OPS"
	_, e = c.Search(ctx, "login bug", &team, 0, 25)
	calls := s.calls("searchIssues")
	last := calls[len(calls)-1]
	if e != nil || issueStringAt(last.vars, "term") != "login bug" || issueCompactValue(issueValueAt(last.vars, "filter")) != `{"team":{"key":{"eq":"OPS"}}}` {
		t.Fatal(last, e)
	}
	s = newLinearStub(t, func(_ string, v any) (int, any) { return linearOK(map[string]any{"issues": linearPage(v, 2)}) })
	c = NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_mine")
	got, e = c.Search(ctx, "  ", nil, 0, 25)
	if e != nil || len(got) != 2 {
		t.Fatal(got, e)
	}
	team = "ENG"
	_, e = c.Search(ctx, "", &team, 0, 25)
	calls = s.calls("")
	if e != nil || issueCompactValue(issueValueAt(calls[0].vars, "filter")) != `{"assignee":{"isMe":{"eq":true}}}` || issueCompactValue(issueValueAt(calls[1].vars, "filter")) != `{"and":[{"assignee":{"isMe":{"eq":true}}},{"team":{"key":{"eq":"ENG"}}}]}` {
		t.Fatal(calls, e)
	}
	s = newLinearStub(t, func(q string, _ any) (int, any) {
		if strings.Contains(q, "searchIssues") {
			t.Error("auth must not fall back")
		}
		return 401, map[string]any{"errors": []any{map[string]any{"message": "Authentication required"}}}
	})
	_, e = NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_auth").Search(ctx, "ENG-1", nil, 0, 25)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Upstream || !strings.Contains(ce.Detail, "authentication") {
		t.Fatal(e)
	}
}
func TestSourceLinearCommentPagingAndFull(t *testing.T) {
	ctx := context.Background()
	s := newLinearStub(t, func(q string, v any) (int, any) {
		if !strings.Contains(q, "comments(first: 100") {
			t.Error(q)
		}
		comment := func(id, at string) any {
			return map[string]any{"id": id, "body": "body " + id, "createdAt": at, "user": map[string]any{"name": "Dana"}, "botActor": nil}
		}
		var nodes []any
		more := issueValueAt(v, "after") == nil
		if more {
			nodes = []any{comment("c3", "2026-10-03T00:00:00.000Z"), comment("c1", "2026-10-01T00:00:00.000Z")}
		} else {
			if issueStringAt(v, "after") != "p2" {
				t.Error(v)
			}
			nodes = []any{comment("c2", "2026-10-02T00:00:00.000Z")}
		}
		return linearOK(map[string]any{"issue": map[string]any{"comments": map[string]any{"nodes": nodes, "pageInfo": map[string]any{"hasNextPage": more, "endCursor": "p2"}}}})
	})
	c := NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_comments")
	all, e := c.ListComments(ctx, "ENG-5")
	if e != nil || len(all) != 3 || all[0].ID != "c1" || all[1].ID != "c2" || all[2].ID != "c3" || all[0].Author != "Dana" {
		t.Fatal(all, e)
	}
	all, e = c.ListCommentsSince(ctx, "ENG-5", "2026-10-02T00:00:00.000Z")
	if e != nil || len(all) != 2 || all[0].ID != "c2" || all[1].ID != "c3" {
		t.Fatal(all, e)
	}
	s = newLinearStub(t, func(q string, _ any) (int, any) {
		if strings.Contains(q, "comments(") {
			return linearOK(map[string]any{"issue": map[string]any{"comments": map[string]any{"nodes": []any{map[string]any{"id": "k1", "body": "hi", "createdAt": "2026-10-01T00:00:00.000Z", "user": nil, "botActor": map[string]any{"name": "GitHub"}}}, "pageInfo": map[string]any{"hasNextPage": false}}}})
		}
		v := linearNode(9).(map[string]any)
		v["description"] = "desc"
		return linearOK(map[string]any{"issue": v})
	})
	full, e := NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_full").GetIssueFull(ctx, "ENG-9")
	if e != nil || full.Key != "ENG-9" || full.DescriptionMD != "desc" || len(full.Comments) != 1 || full.Comments[0].Author != "GitHub" {
		t.Fatal(full, e)
	}
}
func TestSourceLinearMutationInputsAndFailures(t *testing.T) {
	ctx := context.Background()
	s := newLinearStub(t, func(q string, v any) (int, any) {
		if strings.Contains(q, "commentCreate") {
			if issueStringAt(v, "input", "issueId") != "uuid-4" || issueStringAt(v, "input", "body") != "**done**" {
				t.Error(v)
			}
			return linearOK(map[string]any{"commentCreate": map[string]any{"success": true, "comment": map[string]any{"id": "cm1", "url": "https://linear.app/c/cm1"}}})
		}
		return linearOK(map[string]any{"issue": map[string]any{"id": "uuid-4"}})
	})
	r, e := NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_comment").AddComment(ctx, "ENG-4", "**done**")
	if e != nil || r.ID != "cm1" || r.URL == nil || *r.URL != "https://linear.app/c/cm1" || issueStringAt(s.calls("")[0].vars, "id") != "ENG-4" {
		t.Fatal(r, e)
	}
	s = newLinearStub(t, func(q string, _ any) (int, any) {
		if strings.Contains(q, "commentCreate") {
			return linearOK(map[string]any{"commentCreate": map[string]any{"success": false, "comment": nil}})
		}
		if strings.Contains(q, "issueUpdate") {
			return linearOK(map[string]any{"issueUpdate": map[string]any{"success": false}})
		}
		return linearOK(map[string]any{"issue": map[string]any{"id": "uuid-4"}})
	})
	c := NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_not_applied")
	_, e = c.AddComment(ctx, "ENG-4", "x")
	for _, err := range []error{e, c.TransitionIssue(ctx, "ENG-4", "s1")} {
		var ce core.Error
		if !errors.As(err, &ce) || ce.Kind != core.Upstream || !strings.Contains(ce.Detail, "not applied") {
			t.Fatal(err)
		}
	}
	s = newLinearStub(t, func(_ string, _ any) (int, any) {
		return linearOK(map[string]any{"issueUpdate": map[string]any{"success": true}})
	})
	c = NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_update")
	for _, err := range []error{c.TransitionIssue(ctx, "ENG-1", "state-9"), c.AssignIssue(ctx, "ENG-1", "user-3"), c.AssignIssue(ctx, "ENG-1", "-1"), c.AssignIssue(ctx, "ENG-1", " "), c.UpdateDescription(ctx, "ENG-1", "# New\nbody")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	calls := s.calls("")
	want := []string{`{"stateId":"state-9"}`, `{"assigneeId":"user-3"}`, `{"assigneeId":null}`, `{"assigneeId":null}`, `{"description":"# New\nbody"}`}
	for i, v := range calls {
		if issueStringAt(v.vars, "id") != "ENG-1" || issueCompactValue(issueValueAt(v.vars, "input")) != want[i] {
			t.Fatal(i, v)
		}
	}
}
func linearCreateReply(q string, v any) (int, any) {
	if strings.Contains(q, "teams(filter") {
		nodes := []any{}
		if issueStringAt(v, "key") == "ENG" {
			nodes = append(nodes, map[string]any{"id": "team-eng"})
		}
		return linearOK(map[string]any{"teams": map[string]any{"nodes": nodes}})
	}
	if strings.Contains(q, "issueLabels") {
		return 200, `{"data":{"issueLabels":{"nodes":[{"id":"l-bug","name":"Bug","isGroup":false,"team":null},{"id":"l-feat","name":"feature","isGroup":false,"team":{"key":"ENG"}},{"id":"l-grp","name":"Area","isGroup":true,"team":null},{"id":"l-ops","name":"Ops only","isGroup":false,"team":{"key":"OPS"}},{"id":"l-bug2","name":"Bug","isGroup":false,"team":{"key":"ENG"}}]}}}`
	}
	return linearOK(map[string]any{"issueCreate": map[string]any{"success": true, "issue": map[string]any{"identifier": "ENG-77", "url": "https://linear.app/acme/issue/ENG-77"}}})
}
func TestSourceLinearCreateAndTypes(t *testing.T) {
	s := newLinearStub(t, linearCreateReply)
	ctx := context.Background()
	c := NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_create")
	created, e := c.CreateIssue(ctx, "ENG", "bug", "Crash", "steps")
	input := issueValueAt(s.calls("issueCreate")[0].vars, "input")
	if e != nil || created.Key != "ENG-77" || issueStringAt(input, "teamId") != "team-eng" || issueStringAt(input, "title") != "Crash" || issueStringAt(input, "description") != "steps" || issueCompactValue(issueValueAt(input, "labelIds")) != `["l-bug"]` {
		t.Fatal(created, input, e)
	}
	before := len(s.calls("issueLabels"))
	if _, e = c.CreateIssue(ctx, "ENG", "Issue", "A", ""); e != nil {
		t.Fatal(e)
	}
	if len(s.calls("issueLabels")) != before {
		t.Fatal("generic looked up labels")
	}
	if _, e = c.CreateIssue(ctx, "ENG", "Epic", "B", ""); e != nil {
		t.Fatal(e)
	}
	for _, v := range s.calls("issueCreate")[1:] {
		if _, ok := issueObjectGet(issueValueAt(v.vars, "input"), "labelIds"); ok {
			t.Fatal(v)
		}
	}
	before = len(s.calls("issueCreate"))
	_, e = c.CreateIssue(ctx, "NOPE", "Issue", "x", "")
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.NotFound || !strings.Contains(ce.Detail, "NOPE") || len(s.calls("issueCreate")) != before {
		t.Fatal(e)
	}
	types, e := c.ListIssueTypes(ctx, "ENG")
	if e != nil || !reflect.DeepEqual(types, []string{"Issue", "Bug", "feature"}) {
		t.Fatal(types, e)
	}
}
func TestSourceLinearTeamAndPRs(t *testing.T) {
	s := newLinearStub(t, func(q string, _ any) (int, any) {
		if strings.Contains(q, "states(") {
			return 200, `{"data":{"issue":{"state":{"id":"s1"},"team":{"states":{"nodes":[{"id":"s1","name":"Todo","type":"unstarted","position":0},{"id":"s2","name":"Done","type":"completed","position":0}]}}}}}`
		}
		return 200, `{"data":{"issue":{"team":{"members":{"nodes":[{"id":"u1","name":"Dana","displayName":"dana","avatarUrl":null,"active":true},{"id":"u2","name":"Gone","displayName":"gone","avatarUrl":null,"active":false},{"id":"u3","name":"","displayName":"lee","avatarUrl":"https://a/l.png"}]}}}}}`
	})
	ctx := context.Background()
	c := NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_team")
	ts, e := c.ListTransitions(ctx, "ENG-1")
	if e != nil || len(ts) != 1 || ts[0].ID != "s2" || ts[0].Name != "Done" {
		t.Fatal(ts, e)
	}
	users, e := c.ListAssignable(ctx, "ENG-1")
	if e != nil || len(users) != 2 || users[0].DisplayName != "Dana" || users[1].DisplayName != "lee" {
		t.Fatal(users, e)
	}
	s = newLinearStub(t, func(_ string, _ any) (int, any) {
		return 200, `{"data":{"issue":{"attachments":{"nodes":[{"id":"a1","title":"PR #1","subtitle":"Merged","url":"https://github.com/o/r/pull/1","sourceType":"github","updatedAt":"t1","metadata":{}},{"id":"a2","title":"MR !2","subtitle":null,"url":"https://gitlab.com/o/r/-/merge_requests/2","sourceType":"gitlab","updatedAt":"t2","metadata":{"status":"opened","repoName":"r"}},{"id":"a3","title":"Figma","subtitle":null,"url":"https://figma.com/file/x","sourceType":"figma","updatedAt":"t3","metadata":{}}]}}}}`
	})
	dev, e := NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_dev").DevStatus(ctx, "ENG-1")
	if e != nil || len(dev.PullRequests) != 2 || dev.PullRequests[0].ID != "a1" || dev.PullRequests[0].Status != "Merged" || dev.PullRequests[1].ID != "a2" || dev.PullRequests[1].Status != "opened" || len(dev.Branches) != 0 || len(dev.Commits) != 0 {
		t.Fatal(dev, e)
	}
}
func TestSourceLinearExactTeamsAndErrors(t *testing.T) {
	ctx := context.Background()
	s := newLinearStub(t, func(_ string, _ any) (int, any) {
		return 200, `{"data":{"teams":{"nodes":[{"key":"OPS","name":"operations"},{"key":"ENG","name":"Engineering"},{"key":"DES","name":"design"}],"pageInfo":{"hasNextPage":true}}}}`
	})
	teams, more, e := NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_sorted_teams").ListProjectsPaged(ctx)
	keys := []string{}
	for _, v := range teams {
		keys = append(keys, v.Key)
	}
	if e != nil || !more || !reflect.DeepEqual(keys, []string{"DES", "ENG", "OPS"}) {
		t.Fatal(teams, more, e)
	}
	s = newLinearStub(t, func(_ string, v any) (int, any) {
		switch issueStringAt(v, "id") {
		case "GONE-1":
			return 200, `{"data":null,"errors":[{"message":"Entity not found: Issue","extensions":{"code":"INVALID_INPUT"}}]}`
		case "NULL-1":
			return linearOK(map[string]any{"issue": nil})
		case "AUTH-1":
			return 401, `{"errors":[{"message":"Authentication required","extensions":{"type":"authentication error"}}]}`
		case "BAD-1":
			return 400, `{"errors":[{"message":"Variable \"$id\" got invalid value","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
		case "DOWN-1":
			return 502, "<html>bad gateway</html>"
		}
		return 200, "{}"
	})
	c := NewLinearClientWithEndpoint(s.s.URL, "lin_api_source_exact_errors")
	for _, p := range []struct {
		id    string
		kind  core.Kind
		parts []string
	}{{"GONE-1", core.NotFound, nil}, {"NULL-1", core.NotFound, []string{"NULL-1"}}, {"AUTH-1", core.Upstream, []string{"API key"}}, {"BAD-1", core.Invalid, nil}, {"DOWN-1", core.Upstream, []string{"502", "bad gateway"}}, {"EMPTY-1", core.Upstream, []string{"no data"}}} {
		_, e := c.GetIssue(ctx, p.id)
		var ce core.Error
		if !errors.As(e, &ce) || ce.Kind != p.kind {
			t.Fatal(p, e)
		}
		for _, part := range p.parts {
			if !strings.Contains(ce.Detail, part) {
				t.Fatal(p, e)
			}
		}
	}
}
func TestSourceLinearMyWorkAuthorization(t *testing.T) {
	var auth []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		var req struct {
			Query string `json:"query"`
		}
		if e := json.NewDecoder(r.Body).Decode(&req); e != nil {
			t.Error(e)
		}
		if !strings.Contains(req.Query, `assignedIssues(first: 100, orderBy: updatedAt, filter: { state: { type: { nin: ["completed", "canceled"] } } })`) {
			t.Error(req.Query)
		}
		fmt.Fprint(w, `{"data":{"viewer":{"assignedIssues":{"nodes":[]}}}}`)
	}))
	defer s.Close()
	for _, token := range []string{"lin_api_key1", "oauth-access"} {
		got, e := NewLinearClientWithEndpoint(s.URL, token).MyWork(context.Background())
		if e != nil || len(got) != 0 {
			t.Fatal(got, e)
		}
	}
	if !reflect.DeepEqual(auth, []string{"lin_api_key1", "Bearer oauth-access"}) {
		t.Fatal(auth)
	}
}
