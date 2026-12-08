package issueshttp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func testValue(v any, path ...string) any {
	for _, p := range path {
		o, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = o[p]
	}
	return v
}
func responseMap(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var v map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
		t.Fatal(w.Code, w.Body.String(), e)
	}
	return v
}
func accountAt(t *testing.T, f *accountHTTPFixture, site string) string {
	t.Helper()
	return f.create(t, fmt.Sprintf(`{"provider":"jira","label":"work","email":"a@example.com","base_url":%q,"token":"jira-secret-token"}`, site))["id"].(string)
}
func callObject(f *accountHTTPFixture, method, path string, body any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	return f.call(method, path, string(raw))
}
func checkNames(v any, failedOnly bool) []string {
	out := []string{}
	for _, c := range testValue(v, "checks").([]any) {
		if !failedOnly || testValue(c, "ok") == false {
			out = append(out, testValue(c, "name").(string))
		}
	}
	return out
}

const sourceIssueTableMD = "## Steps\n\n1. open\n2. click\n\n| Env | Status |\n|---|---|\n| prod | **down** |\n| stg | ok |\n\n```sh\ncurl x\n```"

type httpJiraPeer struct {
	mu      sync.Mutex
	posted  map[string]any
	tamper  bool
	deletes int
	s       *httptest.Server
}

func newHTTPJiraPeer(t *testing.T) *httpJiraPeer {
	t.Helper()
	j := &httpJiraPeer{}
	j.s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		j.mu.Lock()
		defer j.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "DELETE" {
			j.deletes++
			t.Error("verification must never undo")
			w.WriteHeader(500)
			return
		}
		path := r.URL.Path
		var out any
		switch {
		case strings.HasPrefix(path, "/rest/api/3/issue/createmeta/"):
			tail := strings.TrimPrefix(path, "/rest/api/3/issue/createmeta/")
			parts := strings.Split(tail, "/")
			if parts[0] != "PRJ" {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"errorMessages":["No project could be found"]}`)
				return
			}
			if len(parts) == 2 {
				out = map[string]any{"issueTypes": []any{map[string]any{"id": "10001", "name": "Task", "subtask": false}, map[string]any{"id": "10002", "name": "Bug", "subtask": false}, map[string]any{"id": "10003", "name": "Epic", "subtask": false}}, "total": 3}
			} else {
				fields := []any{}
				for _, f := range []struct {
					id, name string
					required bool
				}{{"summary", "Summary", true}, {"issuetype", "Issue Type", true}, {"project", "Project", true}, {"description", "Description", false}, {"labels", "Labels", false}, {"parent", "Parent", false}} {
					fields = append(fields, map[string]any{"fieldId": f.id, "key": f.id, "name": f.name, "required": f.required, "hasDefaultValue": false})
				}
				fields = append(fields, map[string]any{"fieldId": "reporter", "name": "Reporter", "required": true, "hasDefaultValue": true}, map[string]any{"fieldId": "priority", "name": "Priority", "required": false, "hasDefaultValue": true, "allowedValues": []any{map[string]any{"id": "2", "name": "High"}, map[string]any{"id": "3", "name": "Low"}}})
				if parts[2] == "10002" {
					fields = append(fields, map[string]any{"fieldId": "customfield_100", "key": "customfield_100", "name": "Team", "required": true, "hasDefaultValue": false})
				}
				out = map[string]any{"fields": fields, "total": len(fields)}
			}
		case path == "/rest/api/3/issue" && r.Method == "POST":
			if e := json.NewDecoder(r.Body).Decode(&j.posted); e != nil {
				t.Error(e)
			}
			w.WriteHeader(201)
			out = map[string]any{"id": "10050", "key": "PRJ-7"}
		case strings.HasPrefix(path, "/rest/api/3/issue/"):
			key := strings.TrimPrefix(path, "/rest/api/3/issue/")
			switch key {
			case "PRJ-1", "PRJ-2":
				name, level := "Epic", 1
				if key == "PRJ-2" {
					name, level = "Story", 0
				}
				out = map[string]any{"key": key, "fields": map[string]any{"issuetype": map[string]any{"name": name, "hierarchyLevel": level}}}
			case "PRJ-7":
				sent := testValue(j.posted, "fields")
				labels := testValue(sent, "labels")
				if labels == nil {
					labels = []any{}
				}
				fields := map[string]any{"project": map[string]any{"key": testValue(sent, "project", "key")}, "issuetype": map[string]any{"id": testValue(sent, "issuetype", "id"), "name": "Task"}, "summary": testValue(sent, "summary"), "labels": labels, "priority": map[string]any{"id": testValue(sent, "priority", "id"), "name": "High"}, "parent": map[string]any{"key": testValue(sent, "parent", "key")}, "description": testValue(sent, "description")}
				if j.tamper {
					fields["summary"] = "someone else's summary"
					if content, ok := testValue(fields, "description", "content").([]any); ok {
						for _, node := range content {
							if testValue(node, "type") == "table" {
								o := node.(map[string]any)
								rows := o["content"].([]any)
								o["content"] = rows[:len(rows)-1]
							}
						}
					}
				}
				out = map[string]any{"key": "PRJ-7", "fields": fields}
			default:
				w.WriteHeader(404)
				out = map[string]any{"errorMessages": []string{"Issue does not exist"}}
			}
		default:
			t.Error("unexpected upstream", r.Method, path)
			w.WriteHeader(500)
			out = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(j.s.Close)
	return j
}
func TestSourceHTTPJiraCheckedRoundTrip(t *testing.T) {
	j := newHTTPJiraPeer(t)
	f := setupAccounts(t)
	id := accountAt(t, f, j.s.URL)
	w := callObject(f, "POST", "/issue/"+id+"/issues", map[string]any{"project_key": " PRJ ", "issue_type": "task", "summary": " Login fails ", "description": sourceIssueTableMD, "labels": []string{"sso", "p1"}, "priority": "high", "epic": "PRJ-1"})
	body := responseMap(t, w)
	if w.Code != 200 || body["key"] != "PRJ-7" || body["url"] != j.s.URL+"/browse/PRJ-7" || testValue(body, "verification", "ok") != true {
		t.Fatal(w.Code, body)
	}
	v := testValue(body, "verification")
	if !reflect.DeepEqual(checkNames(v, false), []string{"key", "project", "issue_type", "summary", "labels", "priority", "parent", "description_structure", "description_text"}) {
		t.Fatal(v)
	}
	checks := testValue(v, "checks").([]any)
	if !strings.Contains(testValue(checks[7], "detail").(string), "table[3x2,header]") {
		t.Fatal(v)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	fields := testValue(j.posted, "fields")
	for _, c := range []struct {
		key  string
		want any
	}{{"project", map[string]any{"key": "PRJ"}}, {"issuetype", map[string]any{"id": "10001"}}, {"summary", "Login fails"}, {"labels", []any{"sso", "p1"}}, {"priority", map[string]any{"id": "2"}}, {"parent", map[string]any{"key": "PRJ-1"}}} {
		if !reflect.DeepEqual(testValue(fields, c.key), c.want) {
			t.Fatal(c.key, fields)
		}
	}
	content := testValue(fields, "description", "content").([]any)
	kinds := []string{}
	for _, n := range content {
		kinds = append(kinds, testValue(n, "type").(string))
	}
	if !reflect.DeepEqual(kinds, []string{"heading", "orderedList", "table", "codeBlock"}) {
		t.Fatal(kinds)
	}
	rows := testValue(content[2], "content").([]any)
	cells := testValue(rows[0], "content").([]any)
	if testValue(cells[0], "type") != "tableHeader" {
		t.Fatal(cells)
	}
	cells = testValue(rows[1], "content").([]any)
	paragraphs := testValue(cells[1], "content").([]any)
	text := testValue(paragraphs[0], "content").([]any)
	marks := testValue(text[0], "marks").([]any)
	if testValue(marks[0], "type") != "strong" || len(fields.(map[string]any)) != 7 {
		t.Fatal(fields)
	}
}
func TestSourceHTTPJiraProblemsBeforeCreate(t *testing.T) {
	j := newHTTPJiraPeer(t)
	f := setupAccounts(t)
	id := accountAt(t, f, j.s.URL)
	path := "/issue/" + id + "/issues"
	for _, c := range []struct {
		req    any
		need   []string
		absent string
	}{{map[string]any{"project_key": "NOPE", "issue_type": "Task", "summary": "s"}, []string{"project 'NOPE' does not exist"}, ""}, {map[string]any{"project_key": "PRJ", "issue_type": "Story", "summary": "s"}, []string{"valid types: Task, Bug, Epic"}, ""}, {map[string]any{"project_key": "PRJ", "issue_type": "10002", "summary": "s", "priority": "Urgent", "epic": "PRJ-2", "fields": map[string]any{"bogus": 1, "summary": "x"}}, []string{"as 'Bug'", "priority 'Urgent' is not valid; valid priorities: High, Low", "epic 'PRJ-2' is a Story, not an Epic", "fields.bogus: no such field", "fields.summary: set it with its own argument", "required fields missing: Team (`customfield_100`)"}, "Reporter"}, {map[string]any{"project_key": "PRJ", "issue_type": "Task", "summary": "s", "parent": "PRJ-404"}, []string{"parent 'PRJ-404' does not exist"}, ""}, {map[string]any{"project_key": "PRJ", "issue_type": "Task", "summary": strings.Repeat("x", 256), "labels": []string{"two words"}}, []string{"256 characters; the limit is 255", `"two words"`}, ""}} {
		w := callObject(f, "POST", path, c.req)
		v := responseMap(t, w)
		if w.Code != 400 {
			t.Fatal(w.Code, v)
		}
		message, _ := v["message"].(string)
		for _, n := range c.need {
			if !strings.Contains(message, n) {
				t.Fatal(n, message)
			}
		}
		if c.absent != "" && strings.Contains(message, c.absent) {
			t.Fatal(message)
		}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.posted != nil {
		t.Fatal("created during rejected requests")
	}
}
func TestSourceHTTPJiraMismatchKept(t *testing.T) {
	j := newHTTPJiraPeer(t)
	j.tamper = true
	f := setupAccounts(t)
	id := accountAt(t, f, j.s.URL)
	w := callObject(f, "POST", "/issue/"+id+"/issues", map[string]any{"project_key": "PRJ", "issue_type": "Task", "summary": "Login fails", "description": sourceIssueTableMD})
	body := responseMap(t, w)
	v := testValue(body, "verification")
	if w.Code != 200 || body["key"] != "PRJ-7" || testValue(v, "ok") != false || !reflect.DeepEqual(checkNames(v, true), []string{"summary", "description_structure", "description_text"}) {
		t.Fatal(w.Code, body)
	}
	failed := []any{}
	for _, c := range testValue(v, "checks").([]any) {
		if testValue(c, "ok") == false {
			failed = append(failed, c)
		}
	}
	if !strings.Contains(testValue(failed[0], "detail").(string), "someone else's summary") || !strings.Contains(testValue(failed[1], "detail").(string), "sent table[3x2,header], stored table[2x2,header]") {
		t.Fatal(failed)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.posted == nil || j.deletes != 0 {
		t.Fatal(j)
	}
}

const sourcePageMD = "## Matrix\n\n| TC | Result |\n|---|---|\n| 1 | **ok** |\n| 2 | `fail` |\n\n```sql\nselect ']]>' from t\n```\n\n- [ ] rerun"

type httpWikiPeer struct {
	mu              sync.Mutex
	content         map[string]map[string]any
	writes, deletes int
	tamper          bool
	s               *httptest.Server
}

func newHTTPWikiPeer(t *testing.T) *httpWikiPeer {
	t.Helper()
	st := &httpWikiPeer{content: map[string]map[string]any{}}
	st.s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		defer st.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "DELETE" {
			st.deletes++
			t.Error("must not undo")
			w.WriteHeader(500)
			return
		}
		var out any
		path := r.URL.Path
		var b map[string]any
		if r.Method == "PUT" || r.Method == "POST" {
			if e := json.NewDecoder(r.Body).Decode(&b); e != nil {
				t.Error(e)
			}
		}
		switch {
		case path == "/wiki/rest/api/content" && r.Method == "POST":
			st.writes++
			id := fmt.Sprint(100 + len(st.content))
			stored := map[string]any{"id": id, "type": b["type"], "body": b["body"]}
			if b["type"] == "comment" {
				stored["container"] = map[string]any{"id": testValue(b, "container", "id")}
				stored["_links"] = map[string]any{"self": "/rest/api/content/" + id}
			} else {
				ancestors := b["ancestors"]
				if ancestors == nil {
					ancestors = []any{}
				}
				stored["title"] = b["title"]
				stored["space"] = map[string]any{"key": testValue(b, "space", "key")}
				stored["version"] = map[string]any{"number": 1}
				stored["ancestors"] = ancestors
				stored["_links"] = map[string]any{"webui": "/spaces/X/pages/" + id}
			}
			st.content[id] = stored
			out = stored
		case strings.HasSuffix(path, "/property"):
			out = map[string]any{}
		case strings.HasPrefix(path, "/wiki/rest/api/content/"):
			id := strings.TrimPrefix(path, "/wiki/rest/api/content/")
			stored := st.content[id]
			if r.Method == "PUT" {
				st.writes++
				stored["title"], stored["body"], stored["version"] = b["title"], b["body"], b["version"]
			}
			raw, _ := json.Marshal(stored)
			var clone map[string]any
			_ = json.Unmarshal(raw, &clone)
			if st.tamper && clone != nil {
				if value, ok := testValue(clone, "body", "storage", "value").(string); ok {
					cut := strings.LastIndex(value, "<tr>")
					if cut >= 0 {
						end := strings.Index(value[cut:], "</tr>") + cut + 5
						value = value[:cut] + value[end:]
					}
					testValue(clone, "body", "storage").(map[string]any)["value"] = value
				}
				if clone["type"] == "page" {
					clone["title"] = "Someone else's title"
				}
			}
			out = clone
		default:
			t.Error("unexpected wiki request", r.Method, path)
			w.WriteHeader(500)
			out = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(st.s.Close)
	return st
}
func TestSourceHTTPConfluenceWritesVerified(t *testing.T) {
	wiki := newHTTPWikiPeer(t)
	f := setupAccounts(t)
	id := accountAt(t, f, wiki.s.URL)
	q := "?account_id=" + id
	w := callObject(f, "POST", "/issue/confluence/pages"+q, map[string]any{"space_key": "ENG", "title": "Plan", "parent_id": "42", "body_md": sourcePageMD})
	body := responseMap(t, w)
	v := testValue(body, "verification")
	if w.Code != 200 || body["title"] != "Plan" || testValue(v, "ok") != true || !reflect.DeepEqual(checkNames(v, false), []string{"title", "space", "parent", "version", "body_structure", "body_text"}) {
		t.Fatal(w.Code, body)
	}
	pageID := body["id"].(string)
	checks := testValue(v, "checks").([]any)
	if !strings.Contains(testValue(checks[4], "detail").(string), "table[3x2,header]") {
		t.Fatal(v)
	}
	wiki.mu.Lock()
	sent := testValue(wiki.content[pageID], "body", "storage", "value").(string)
	wiki.mu.Unlock()
	for _, p := range []string{"<tr><th><p>TC</p></th><th><p>Result</p></th></tr>", `<ac:parameter ac:name="language">sql</ac:parameter>`, "select ']]]]><![CDATA[>' from t", "<ac:task-list>"} {
		if !strings.Contains(sent, p) {
			t.Fatal(p, sent)
		}
	}
	w = callObject(f, "PUT", "/issue/confluence/pages/"+pageID+q, map[string]any{"body_md": "# Updated\n\n| a |\n|---|\n| b |", "base_version": 1})
	body = responseMap(t, w)
	v = testValue(body, "verification")
	if w.Code != 200 || testValue(v, "ok") != true || !reflect.DeepEqual(checkNames(v, false), []string{"title", "space", "version", "body_structure", "body_text"}) || testValue(testValue(v, "checks").([]any)[2], "detail") != "expected 2, got 2" {
		t.Fatal(w.Code, body)
	}
	w = callObject(f, "POST", "/issue/confluence/pages/"+pageID+"/comments"+q, map[string]any{"body_md": "Looks good:\n\n| k | v |\n|---|---|\n| a | 1 |"})
	body = responseMap(t, w)
	v = testValue(body, "verification")
	if _, ok := body["id"].(string); !ok {
		t.Fatal(body)
	}
	if w.Code != 200 || testValue(v, "ok") != true || !reflect.DeepEqual(checkNames(v, false), []string{"container", "body_structure", "body_text"}) {
		t.Fatal(w.Code, body)
	}
	// Additive stale-version proof: no second write occurs after conflict.
	wiki.mu.Lock()
	before := wiki.writes
	wiki.mu.Unlock()
	w = callObject(f, "PUT", "/issue/confluence/pages/"+pageID+q, map[string]any{"body_md": "replacement", "base_version": 1})
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	wiki.mu.Lock()
	defer wiki.mu.Unlock()
	if wiki.writes != before {
		t.Fatal("stale write was sent")
	}
}
func TestSourceHTTPConfluenceMismatchKept(t *testing.T) {
	wiki := newHTTPWikiPeer(t)
	wiki.tamper = true
	f := setupAccounts(t)
	id := accountAt(t, f, wiki.s.URL)
	w := callObject(f, "POST", "/issue/confluence/pages?account_id="+id, map[string]any{"space_key": "ENG", "title": "Plan", "body_md": sourcePageMD})
	body := responseMap(t, w)
	v := testValue(body, "verification")
	if w.Code != 200 || testValue(v, "ok") != false || !reflect.DeepEqual(checkNames(v, true), []string{"title", "body_structure", "body_text"}) {
		t.Fatal(w.Code, body)
	}
	failed := []any{}
	for _, c := range testValue(v, "checks").([]any) {
		if testValue(c, "ok") == false {
			failed = append(failed, c)
		}
	}
	if !strings.Contains(testValue(failed[1], "detail").(string), "sent table[3x2,header], stored table[2x2,header]") {
		t.Fatal(failed)
	}
	wiki.mu.Lock()
	n := len(wiki.content)
	wiki.mu.Unlock()
	if n != 1 {
		t.Fatal("page not kept", n)
	}
	w = callObject(f, "POST", "/issue/confluence/pages/"+body["id"].(string)+"/comments?account_id="+id, map[string]any{"body_md": "| k |\n|---|\n| a |"})
	body = responseMap(t, w)
	if w.Code != 200 || testValue(body, "verification", "ok") != false {
		t.Fatal(w.Code, body)
	}
	wiki.mu.Lock()
	defer wiki.mu.Unlock()
	if wiki.deletes != 0 || len(wiki.content) != 2 {
		t.Fatal(wiki)
	}
}
func TestSourceHTTPMalformedStorageRefused(t *testing.T) {
	wiki := newHTTPWikiPeer(t)
	f := setupAccounts(t)
	id := accountAt(t, f, wiki.s.URL)
	for _, c := range []struct {
		path string
		body any
	}{{"/issue/confluence/pages?account_id=" + id, map[string]any{"space_key": "ENG", "title": "T", "body_html": "<p>a<br>b</p>"}}, {"/issue/confluence/pages/1/comments?account_id=" + id, map[string]any{"body_html": "<p>R&D</p>"}}} {
		w := callObject(f, "POST", c.path, c.body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "not well-formed XHTML") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	html := `<ac:structured-macro ac:name="toc" /><p>R&amp;D</p>`
	w := callObject(f, "POST", "/issue/confluence/pages?account_id="+id, map[string]any{"space_key": "ENG", "title": "T", "body_html": html})
	body := responseMap(t, w)
	if w.Code != 200 || testValue(body, "verification", "ok") != true {
		t.Fatal(w.Code, body)
	}
	wiki.mu.Lock()
	defer wiki.mu.Unlock()
	if wiki.writes != 1 || testValue(wiki.content[body["id"].(string)], "body", "storage", "value") != html {
		t.Fatal(wiki)
	}
}
