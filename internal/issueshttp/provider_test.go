package issueshttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/identity"
	"strings"
	"testing"
)

type issueRouteCase struct{ method, path, body string }

func sourceAccountRoutes(id string) []issueRouteCase {
	q := "account_id=" + id
	return []issueRouteCase{{"GET", "/issue/projects?" + q, ""}, {"GET", "/issue/search?" + q + "&q=x", ""}, {"GET", "/issue/my-work?" + q, ""}, {"GET", "/issue/confluence/spaces?" + q, ""}, {"GET", "/issue/confluence/search?" + q + "&q=x", ""}, {"POST", "/issue/confluence/pages?" + q, `{"space_key":"S","title":"T","body_md":"b"}`}, {"GET", "/issue/confluence/pages/1?" + q, ""}, {"PUT", "/issue/confluence/pages/1?" + q, `{"body_md":"b"}`}, {"GET", "/issue/confluence/pages/1/comments?" + q, ""}, {"POST", "/issue/confluence/pages/1/comments?" + q, `{"body_md":"b"}`}, {"GET", "/issue/" + id + "/K-1", ""}, {"GET", "/issue/" + id + "/K-1/full", ""}, {"GET", "/issue/" + id + "/K-1/devstatus", ""}, {"GET", "/issue/" + id + "/K-1/transitions", ""}, {"POST", "/issue/" + id + "/K-1/transitions", `{"transition_id":"21"}`}, {"GET", "/issue/" + id + "/K-1/assignable", ""}, {"PUT", "/issue/" + id + "/K-1/assignee", `{"account_id":"-1"}`}, {"GET", "/issue/" + id + "/K-1/attachment/9", ""}, {"GET", "/issue/" + id + "/PRJ/issue-types", ""}, {"POST", "/issue/" + id + "/issues", `{"project_key":"PRJ","issue_type":"Task","summary":"s"}`}, {"POST", "/issue/" + id + "/K-1/comment", `{"body":"hi"}`}, {"GET", "/issue/" + id + "/K-1/editmeta", ""}, {"PUT", "/issue/" + id + "/K-1/fields", `{"fields":{}}`}, {"PUT", "/issue/" + id + "/K-1/description", `{"body_md":""}`}, {"PATCH", "/issue/accounts/" + id, `{}`}, {"DELETE", "/issue/accounts/" + id, ""}}
}
func TestSourceHTTPAllAccountRoutesOwnership(t *testing.T) {
	f := setupAccounts(t)
	id := f.create(t, jiraAccount)["id"].(string)
	row, e := f.repo.GetAccount(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	f.actor = f.bob
	for _, c := range sourceAccountRoutes(id) {
		w := f.call(c.method, c.path, c.body)
		if w.Code != 403 || !strings.Contains(w.Body.String(), `"code":"forbidden"`) {
			t.Errorf("%s %s: %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
	if v, ok, e := f.sec.Get(row.TokenRef); e != nil || !ok || v != "old-token" {
		t.Fatal(ok, e)
	}
	f.actor = f.alice
	w := f.call("GET", "/issue/accounts", "")
	var own []map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &own); e != nil || len(own) != 1 {
		t.Fatal(w.Code, w.Body.String(), e)
	}
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"label":"work"`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceHTTPUnknownAccountAllRoutes(t *testing.T) {
	f := setupAccounts(t)
	for _, c := range sourceAccountRoutes("no-such-account") {
		w := f.call(c.method, c.path, c.body)
		if w.Code != 404 {
			t.Errorf("%s %s: %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
}
func TestSourceHTTPOwnerRootUpstreamAndMissingToken(t *testing.T) {
	f := setupAccounts(t)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	id := f.create(t, fmt.Sprintf(`{"provider":"jira","label":"work","email":"a@example.com","base_url":%q,"token":"fixture"}`, closed.URL))["id"].(string)
	for _, u := range []identity.User{f.alice, f.root} {
		f.actor = u
		w := f.call("GET", "/issue/"+id+"/K-1/transitions", "")
		if w.Code != 502 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	row, e := f.repo.GetAccount(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	if e = f.sec.Delete(row.TokenRef); e != nil {
		t.Fatal(e)
	}
	for _, c := range sourceAccountRoutes(id)[:24] {
		w := f.call(c.method, c.path, c.body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "token missing") {
			t.Errorf("%s %s: %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
}
func TestSourceHTTPWrongProviderAndWriteValidation(t *testing.T) {
	f := setupAccounts(t)
	id := f.create(t, `{"provider":"linear","label":"lin","email":"","base_url":"","token":"lin_api_fixture"}`)["id"].(string)
	for _, c := range []issueRouteCase{{"GET", "/issue/search?account_id=" + id + "&jql=project+%3D+X", ""}, {"GET", "/issue/" + id + "/K-1/attachment/1", ""}, {"PUT", "/issue/" + id + "/K-1/fields", `{"fields":{}}`}, {"GET", "/issue/confluence/spaces?account_id=" + id, ""}, {"GET", "/issue/confluence/pages/1?account_id=" + id, ""}} {
		w := f.call(c.method, c.path, c.body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "Linear") {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
	w := f.call("GET", "/issue/"+id+"/K-1/editmeta", "")
	if w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, c := range []issueRouteCase{{"POST", "/issue/missing/K-1/transitions", `{}`}, {"PUT", "/issue/missing/K-1/assignee", `{}`}, {"POST", "/issue/missing/K-1/comment", `{}`}, {"PUT", "/issue/missing/K-1/fields", `{"fields":[]}`}, {"PUT", "/issue/missing/K-1/description", `{}`}, {"POST", "/issue/missing/issues", `{"project_key":"","issue_type":"","summary":""}`}} {
		w = f.call(c.method, c.path, c.body)
		if w.Code != 400 {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
}
func TestProviderOperationUsesMatchedRouteNotIdentifierSuffix(t *testing.T) {
	f := setupAccounts(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/api/3/issue/full":
			if r.URL.Query().Get("expand") != "" {
				t.Error("bare key full routed to expanded view", r.URL.String())
			}
			fmt.Fprint(w, `{"key":"full","fields":{"summary":"plain","status":{"name":"ok"},"issuetype":{"name":"Task"}}}`)
		case "/wiki/rest/api/content/comments":
			if r.URL.Query().Get("expand") != "body.storage,version,space" {
				t.Error("bare pageID comments routed to comment list", r.URL.String())
			}
			fmt.Fprint(w, `{"id":"comments","title":"page","body":{"storage":{"value":"<p>body</p>"}}}`)
		default:
			t.Error("wrong operation", r.URL.String())
			w.WriteHeader(500)
		}
	}))
	defer up.Close()
	id := accountAt(t, f, up.URL)
	for _, path := range []string{"/issue/" + id + "/full", "/issue/confluence/pages/comments?account_id=" + id} {
		w := f.call("GET", path, "")
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
}
func TestSourceHTTPRemainingLocalRouteAssertions(t *testing.T) {
	f := setupAccounts(t)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	jira := accountAt(t, f, closed.URL)
	linear := f.create(t, `{"provider":"linear","label":"lin","email":"","base_url":"","token":"lin_api_fixture"}`)["id"].(string)
	for _, c := range []struct{ path, needle string }{{"/issue/search?account_id=" + linear + "&jql=project%20%3D%20X", "Linear account"}, {"/issue/search?account_id=" + linear + "&query=project%20%3D%20X", "IssueFilter"}, {"/issue/search?account_id=" + jira + "&filter=%7B%7D", "Jira account"}} {
		w := f.call("GET", c.path, "")
		if w.Code != 400 || !strings.Contains(w.Body.String(), c.needle) {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
	for _, c := range sourceAccountRoutes(linear) {
		if !strings.Contains(c.path, "/confluence/") {
			continue
		}
		w := f.call(c.method, c.path, c.body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "Linear") {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
	for _, c := range []struct{ method, path, body, needle string }{{"POST", "/issue/" + jira + "/K-1/transitions", `{}`, "transition_id"}, {"PUT", "/issue/" + jira + "/K-1/assignee", `{}`, "account_id"}, {"POST", "/issue/" + jira + "/K-1/comment", `{}`, "body"}, {"POST", "/issue/" + jira + "/issues", `{"project_key":"PRJ","issue_type":"Task","summary":" "}`, "summary"}, {"POST", "/issue/" + jira + "/issues", `{"project_key":"","issue_type":"Task","summary":"s"}`, "project_key"}, {"PUT", "/issue/" + jira + "/K-1/fields", `{"fields":[1]}`, "object"}, {"PUT", "/issue/" + jira + "/K-1/description", `{}`, "body_md"}, {"POST", "/issue/confluence/pages?account_id=" + jira, `{"space_key":" ","title":"T"}`, "space_key"}, {"POST", "/issue/confluence/pages/1/comments?account_id=" + jira, `{}`, "body_md"}} {
		w := f.call(c.method, c.path, c.body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), c.needle) {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
	if w := f.call("GET", "/issue/search?q=x", ""); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	w := f.call("POST", "/issue/"+jira+"/issues", `{"project_key":"PRJ","issue_type":"Task","summary":"s"}`)
	if w.Code != 502 || !strings.Contains(w.Body.String(), "jira createmeta") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestHTTPRouteSpecificityAndQueryDecoding(t *testing.T) {
	f := setupAccounts(t)
	for _, c := range []struct{ method, path string }{{"GET", "/issue/confluence/pages"}, {"GET", "/issue/accounts/any"}, {"DELETE", "/issue/confluence/spaces"}} {
		w := f.call(c.method, c.path, "")
		if w.Code != 405 {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest("GET", "/api/v1/issue/search?a=%2B+b&x=%XX&bad=%E2%82&last=one&last=two", nil)
	p := issueParams(r)
	if p["a"] != "+ b" || p["x"] != "%XX" || p["bad"] != "�" || p["last"] != "two" {
		t.Fatal(p)
	}
}
func TestHTTPSourceInvalidUTF8Path(t *testing.T) {
	f := setupAccounts(t)
	w := f.call("GET", "/issue/account/%FF", "")
	if w.Code != 400 || w.Body.String() != "Invalid URL: Invalid UTF-8 in `key`" {
		t.Fatal(w.Code, w.Body.String())
	}
}
