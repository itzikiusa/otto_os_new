package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/core"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func linearFixture(t *testing.T, name string) any {
	t.Helper()
	b, e := os.ReadFile("testdata/source-linear-" + name + ".json")
	if e != nil {
		t.Fatal(e)
	}
	v, e := issueJSON(b)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceLinearAuthFilterErrors(t *testing.T) {
	for _, c := range [][2]string{{" lin_api_abc ", "lin_api_abc"}, {"oauth-tok", "Bearer oauth-tok"}, {"Bearer x", "Bearer x"}} {
		if got := linearAuthValue(c[0]); got != c[1] {
			t.Fatal(got)
		}
	}
	if _, e := parseLinearFilter(`{"team":{"key":{"eq":"ENG"}}}`); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{"", "project = X", "[1]", `"x"`} {
		_, e := parseLinearFilter(bad)
		var ce core.Error
		if !errors.As(e, &ce) || ce.Kind != core.Invalid {
			t.Fatal(bad, e)
		}
	}
	for _, c := range []struct {
		raw    string
		status int
		kind   core.Kind
		part   string
	}{{`{"message":"Entity not found: Issue","extensions":{"code":"INVALID_INPUT"}}`, 200, core.NotFound, "Entity not found"}, {`{"message":"Authentication required","extensions":{"type":"authentication error"}}`, 400, core.Upstream, "API key"}, {`{"message":"Field 'x' not defined","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}`, 400, core.Invalid, "Field 'x'"}, {`{"message":"Rate limited","extensions":{"code":"RATELIMITED"}}`, 429, core.Upstream, "Rate limited"}} {
		v, _ := issueJSON([]byte(c.raw))
		e := linearMapError("issue", c.status, v)
		var ce core.Error
		if !errors.As(e, &ce) || ce.Kind != c.kind || !strings.Contains(ce.Detail, c.part) {
			t.Fatal(e)
		}
	}
}
func TestSourceLinearMappings(t *testing.T) {
	b := linearFixture(t, "brief")
	sm := linearSummary(b)
	mw := linearMyWork(b)
	if sm.Key != "ENG-12" || sm.Status != "In Progress" || sm.IssueType != "Sub-issue" || sm.ParentKey == nil || *sm.ParentKey != "ENG-1" || sm.Assignee == nil || *sm.Assignee != "Dana" || sm.Updated == nil || *sm.Updated != "2026-10-01T10:00:00.000Z" {
		t.Fatal(sm)
	}
	if mw.ProjectKey != "ENG" || mw.ProjectName != "Engineering" || mw.Priority == nil || *mw.Priority != "High" || mw.ParentSummary == nil || *mw.ParentSummary != "Auth epic" {
		t.Fatal(mw)
	}
	b, _ = issueJSON([]byte(`{"priority":0,"priorityLabel":"No priority","parent":null,"assignee":null}`))
	mw = linearMyWork(b)
	sm = linearSummary(b)
	if mw.Priority != nil || mw.ParentKey != nil || sm.IssueType != GenericIssueType || sm.Assignee != nil {
		t.Fatal(mw, sm)
	}
	states := linearTransitions(linearFixture(t, "states"))
	names := []string{}
	for _, st := range states {
		names = append(names, st.Name)
	}
	if !reflect.DeepEqual(names, []string{"Backlog", "Todo", "In Review", "Done"}) || states[0].ID != "s0" || states[0].ToStatus != "Backlog" {
		t.Fatal(states)
	}
	c, _ := issueJSON([]byte(`{"id":"c1","body":"hi","createdAt":"2026-10-01T00:00:00.000Z","user":null,"botActor":{"name":"GitHub"}}`))
	comment := linearComment(c)
	if comment.Author != "GitHub" || comment.BodyMD != "hi" {
		t.Fatal(comment)
	}
}
func TestSourceLinearFullMapping(t *testing.T) {
	i := linearFixture(t, "full")
	f := ParseLinearIssueFull(i)
	if f.Key != "ENG-12" || f.ID != "uuid-12" || f.IssueType != GenericIssueType || f.DescriptionMD != "# Steps\n1. x" || f.Priority == nil || *f.Priority != "Urgent" || f.Estimate == nil || *f.Estimate != "3 pts" || !reflect.DeepEqual(f.Labels, []string{"Bug", "Auth"}) || f.Assignee == nil || f.Assignee.AccountID != "u1" || f.Reporter == nil || f.Reporter.DisplayName != "Lee" {
		t.Fatal(f)
	}
	fields := map[string]string{}
	for _, v := range f.Fields {
		fields[v.Key] = v.Value
	}
	if fields["team"] != "Engineering (ENG)" || fields["cycle"] != "Cycle 7" || fields["projectMilestone"] != "" || !strings.Contains(fields["attachments"], "https://docs.example/spec") {
		t.Fatal(fields)
	}
	rels := [][2]string{}
	for _, v := range f.Links {
		rels = append(rels, [2]string{v.Rel, v.Key})
	}
	if !reflect.DeepEqual(rels, [][2]string{{"Sub-issue", "ENG-13"}, {"blocks", "ENG-20"}, {"is blocked by", "ENG-5"}}) {
		t.Fatal(rels)
	}
	if len(f.History) != 2 || f.History[0].Items[0].Field != "priority" || f.History[0].Items[0].From != "Medium" || f.History[0].Items[0].To != "Urgent" || f.History[1].Items[0].To != "In Progress" {
		t.Fatal(f.History)
	}
	prs := linearPRs(issueValueAt(i, "attachments"))
	if len(prs) != 1 || prs[0].Status != "open" || prs[0].Repo != "app" {
		t.Fatal(prs)
	}
}
func TestLinearGraphQLTransport(t *testing.T) {
	for _, token := range []string{"lin_api_private", "private-oauth", "Bearer fixture"} {
		t.Run(token, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "POST" || r.Header.Get("Authorization") != linearAuthValue(token) || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "application/json" {
					t.Error(r.Method, r.Header)
				}
				fmt.Fprint(w, `{"data":{"teams":{"nodes":[{"key":"Z","name":"Zoo"},{"key":"A","name":"Alpha"}],"pageInfo":{"hasNextPage":true}}}}`)
			}))
			defer server.Close()
			got, more, e := NewLinearClientWithEndpoint(server.URL, token).ListProjectsPaged(context.Background())
			if e != nil || !more || len(got) != 2 || got[0].Key != "A" || calls.Load() != 1 {
				t.Fatal(got, more, e)
			}
		})
	}
	for _, c := range []struct {
		status int
		raw    string
		kind   core.Kind
		part   string
	}{{200, `{"errors":[{"message":"Entity not found"}]}`, core.NotFound, "Entity not found"}, {400, `{"errors":[{"message":"bad","extensions":{"code":"INVALID_INPUT"}}]}`, core.Invalid, "bad"}, {401, `{"errors":[{"message":"wrong"}]}`, core.Upstream, "API key"}, {429, `too busy`, core.Upstream, "429 Too Many Requests"}, {200, `{}`, core.Upstream, "no data"}, {200, `{"errors":[null],"data":{}}`, core.Upstream, "unknown error"}} {
		t.Run(fmt.Sprint(c.status, c.raw), func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(c.status)
				fmt.Fprint(w, c.raw)
			}))
			defer s.Close()
			_, _, e := NewLinearClientWithEndpoint(s.URL, "fixture").ListProjectsPaged(context.Background())
			var ce core.Error
			if !errors.As(e, &ce) || ce.Kind != c.kind || !strings.Contains(ce.Detail, c.part) || calls.Load() != 1 {
				t.Fatal(e, calls.Load())
			}
		})
	}
	s := httptest.NewServer(http.NotFoundHandler())
	s.Close()
	_, _, e := NewLinearClientWithEndpoint(s.URL, "fixture").ListProjectsPaged(context.Background())
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Upstream {
		t.Fatal(e)
	}
}
func TestLinearCursorWalkSource(t *testing.T) {
	var calls atomic.Int32
	var firsts []int
	var afters []any
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if e := json.NewDecoder(r.Body).Decode(&req); e != nil {
			t.Error(e)
		}
		first := int(req.Variables["first"].(float64))
		firsts = append(firsts, first)
		afters = append(afters, req.Variables["after"])
		offset := 0
		if a, ok := req.Variables["after"].(string); ok {
			fmt.Sscanf(a, "at-%d", &offset)
		}
		nodes := []any{}
		for i := 0; i < first; i++ {
			nodes = append(nodes, map[string]any{"identifier": fmt.Sprintf("ENG-%d", offset+i)})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"searchIssues": map[string]any{"nodes": nodes, "pageInfo": map[string]any{"hasNextPage": true, "endCursor": fmt.Sprintf("at-%d", offset+first)}}}})
	}))
	defer s.Close()
	c := NewLinearClientWithEndpoint(s.URL, "walk-fixture-unique")
	ctx := context.Background()
	a, e := c.Search(ctx, "login", nil, 0, 2)
	if e != nil || len(a) != 2 {
		t.Fatal(a, e)
	}
	a, e = c.Search(ctx, "login", nil, 2, 2)
	if e != nil || a[0].Key != "ENG-2" || calls.Load() != 2 || afters[1] != "at-2" {
		t.Fatal(a, e, calls.Load(), afters)
	}
	a, e = c.Search(ctx, "login", nil, 0, 0)
	if e != nil || len(a) != 1 || firsts[2] != 1 || afters[2] != nil {
		t.Fatal(a, e, firsts, afters)
	}
	_, e = c.Search(ctx, "another", nil, 5000, 1000)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Invalid || !strings.Contains(ce.Detail, "run the search again") || calls.Load() != 13 {
		t.Fatal(e, calls.Load())
	}
	before := calls.Load()
	if _, e = c.SearchFilter(ctx, `[1]`, 0, 10); e == nil || calls.Load() != before {
		t.Fatal(e, calls.Load())
	}
}
