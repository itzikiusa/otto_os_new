package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSourceJiraCleartextRefused(t *testing.T) {
	c := NewJiraClient("http://example.com", "me@x", "token")
	_, e := c.ListProjects(context.Background())
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Invalid || !strings.Contains(e.Error(), "jira base url") {
		t.Fatal(e)
	}
	_, e = c.ListTransitions(context.Background(), "K-1")
	if !errors.As(e, &ce) || ce.Kind != core.Invalid {
		t.Fatal(e)
	}
}
func TestSourceJiraSummariesCarryContext(t *testing.T) {
	c := NewJiraClient("https://acme.atlassian.net", "me@x", "t")
	b, e := issueJSON([]byte(`{"issues":[{"key":"CS3-1","fields":{"summary":"S","status":{"name":"Done"},"issuetype":{"name":"Story"},"parent":{"key":"CS3-0"},"assignee":{"displayName":"Dana"},"fixVersions":[{"name":"6.23.0"},{"name":"6.24.0"}],"updated":"2026-10-01T10:00:00.000+0000"}},{"key":"CS3-2","fields":{"summary":"bare","assignee":null}}]}`))
	if e != nil {
		t.Fatal(e)
	}
	got := c.parseIssueSummaries(b)
	if got[0].ParentKey == nil || *got[0].ParentKey != "CS3-0" || got[0].Assignee == nil || *got[0].Assignee != "Dana" || strings.Join(got[0].FixVersions, ",") != "6.23.0,6.24.0" || got[0].Updated == nil || got[0].URL != "https://acme.atlassian.net/browse/CS3-1" {
		t.Fatal(got)
	}
	if got[1].ParentKey != nil || got[1].Assignee != nil {
		t.Fatal(got[1])
	}
	raw, _ := json.Marshal(got[1])
	if strings.Contains(string(raw), "fix_versions") || strings.Contains(string(raw), "parent_key") {
		t.Fatal(string(raw))
	}
}
func TestSourceJiraWalkSitesIsolated(t *testing.T) {
	site := func(prefix string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := 0
			if token := r.URL.Query().Get("nextPageToken"); token != "" {
				if token != prefix+"-next" {
					t.Error("wrong site token")
				}
				start = 100
			}
			issues := []any{}
			for i := start; i < start+100; i++ {
				issues = append(issues, map[string]any{"key": fmt.Sprintf("%s-%d", prefix, i), "fields": map[string]any{"summary": fmt.Sprintf("%s issue %d", prefix, i)}})
			}
			json.NewEncoder(w).Encode(map[string]any{"issues": issues, "nextPageToken": prefix + "-next"})
		}))
	}
	a, b := site("A"), site("B")
	defer a.Close()
	defer b.Close()
	ca, cb := NewJiraClient(a.URL, "same@example.test", "same-token"), NewJiraClient(b.URL, "same@example.test", "same-token")
	for _, c := range []struct {
		client *JiraClient
		start  uint32
		key    string
	}{{ca, 0, "A-0"}, {cb, 0, "B-0"}, {ca, 25, "A-25"}, {ca, 100, "A-100"}} {
		got, e := c.client.SearchJQL(context.Background(), "project = SITE_ISOLATION_FIXTURE", c.start)
		if e != nil || len(got) == 0 || got[0].Key != c.key {
			t.Fatal(got, e)
		}
	}
}
func TestSourceJiraProjectsWalkEveryPageAndCap(t *testing.T) {
	for _, capFixture := range []bool{false, true} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
			end := start + 100
			if !capFixture {
				end = min(end, 230)
			}
			values := []any{}
			for i := start; i < end; i++ {
				values = append(values, map[string]any{"key": fmt.Sprintf("P%d", i), "name": fmt.Sprintf("p%d", i)})
			}
			json.NewEncoder(w).Encode(map[string]any{"values": values, "startAt": start, "total": 230, "isLast": !capFixture && end == 230})
		}))
		got, trunc, e := NewJiraClient(s.URL, "e", "t").ListProjectsPaged(context.Background())
		s.Close()
		if e != nil {
			t.Fatal(e)
		}
		if capFixture {
			if !trunc || len(got) != 2000 {
				t.Fatal(len(got), trunc)
			}
		} else if trunc || len(got) != 230 || got[229].Key != "P229" {
			t.Fatal(len(got), trunc)
		}
	}
}
func TestSourceJiraExpiredWalkErrors(t *testing.T) {
	var n atomic.Uint32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := n.Add(1) - 1
		issues := []any{}
		for i := 0; i < 100; i++ {
			issues = append(issues, map[string]any{"key": fmt.Sprintf("K-%d-%d", p, i), "fields": map[string]any{"summary": "s"}})
		}
		json.NewEncoder(w).Encode(map[string]any{"issues": issues, "nextPageToken": fmt.Sprintf("t%d", p)})
	}))
	defer s.Close()
	_, e := NewJiraClient(s.URL, "e", "t").SearchJQL(context.Background(), "project = EXPIRED_WALK_TEST", 5000)
	if e == nil || !strings.Contains(e.Error(), "result window expired") {
		t.Fatal(e)
	}
}
