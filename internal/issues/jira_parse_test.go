package issues

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestSourceJiraParseTransitions(t *testing.T) {
	body, e := issueJSON([]byte(`{"transitions":[{"id":"11","name":"To Do","to":{"name":"To Do","id":"1"}},{"id":"21","name":"In Progress","to":{"name":"In Progress","id":"3"}},{"id":"31","name":"Done","to":{"name":"Done","id":"5"}}]}`))
	if e != nil {
		t.Fatal(e)
	}
	got := parseTransitions(body)
	if len(got) != 3 || got[0].ID != "11" || got[0].Name != "To Do" || got[0].ToStatus != "To Do" || got[1].Name != "In Progress" || got[2].ToStatus != "Done" {
		t.Fatal(got)
	}
}
func TestJiraTransitionsRequireStringID(t *testing.T) {
	body, _ := issueJSON([]byte(`{"transitions":[{}, {"id":17}, {"id":"","name":"empty-is-valid"}]}`))
	got := parseTransitions(body)
	if len(got) != 1 || got[0].Name != "empty-is-valid" {
		t.Fatal(got)
	}
}
func TestSourceJiraBuildCreateIssueBody(t *testing.T) {
	adf := ADFDocument{"type": "doc", "version": 1, "content": []any{}}
	body := BuildCreateIssueBody("PROJ", "Story", "My summary", adf)
	if issueStringAt(body, "fields", "project", "key") != "PROJ" || issueStringAt(body, "fields", "issuetype", "name") != "Story" || issueStringAt(body, "fields", "summary") != "My summary" || !reflect.DeepEqual(issueValueAt(body, "fields", "description"), adf) {
		t.Fatal(body)
	}
	body = BuildCreateIssueBody("ALPHA", "Bug", "A crash bug", nil)
	if issueStringAt(body, "fields", "issuetype", "name") != "Bug" || issueStringAt(body, "fields", "project", "key") != "ALPHA" {
		t.Fatal(body)
	}
	raw, e := json.Marshal(body)
	if e != nil || len(raw) == 0 {
		t.Fatal(e)
	}
}
func sourceJiraFullFixture(t *testing.T) (any, any) {
	t.Helper()
	raw, e := os.ReadFile("testdata/source-jira-issue.json")
	if e != nil {
		t.Fatal(e)
	}
	v, e := issueJSON(raw)
	if e != nil {
		t.Fatal(e)
	}
	return issueValueAt(v, "body"), issueValueAt(v, "names")
}
func TestSourceJiraParseFullIssue(t *testing.T) {
	body, names := sourceJiraFullFixture(t)
	issue := ParseIssueFull(body, names, "https://example.atlassian.net")
	if issue.Key != "PROJ-123" || issue.ID != "10001" || issue.Summary != "Login page crashes on mobile" || issue.Status != "In Progress" || issue.IssueType != "Bug" || issue.URL != "https://example.atlassian.net/browse/PROJ-123" || issue.Priority == nil || *issue.Priority != "High" || strings.Join(issue.Labels, ",") != "mobile,crash" {
		t.Fatal(issue)
	}
	if !strings.Contains(issue.DescriptionMD, "Steps to reproduce") {
		t.Fatal(issue.DescriptionMD)
	}
	if issue.Assignee == nil || issue.Assignee.AccountID != "acc-1" || issue.Assignee.DisplayName != "Alice Smith" || issue.Assignee.AvatarURL == nil || *issue.Assignee.AvatarURL != "https://cdn.example.com/alice.png" || issue.Reporter == nil || issue.Reporter.DisplayName != "Bob Jones" {
		t.Fatal(issue.Assignee, issue.Reporter)
	}
	found := false
	for _, f := range issue.Fields {
		if f.Key == "customfield_10016" {
			found = true
			if f.Name != "Story Points" || f.Value != "8" {
				t.Fatal(f)
			}
		}
	}
	if !found {
		t.Fatal("story points missing")
	}
	if len(issue.Attachments) != 1 {
		t.Fatal(issue.Attachments)
	}
	a := issue.Attachments[0]
	if a.ID != "att-99" || a.Filename != "screenshot.png" || a.MIME != "image/png" || a.Size != 45678 || a.Author != "Alice Smith" {
		t.Fatal(a)
	}
	if len(issue.Links) == 0 {
		t.Fatal("links missing")
	}
	found = false
	for _, l := range issue.Links {
		if l.Key == "PROJ-100" {
			found = true
			if l.Rel != "blocks" || l.Summary != "Auth service down" || l.Status != "Open" || l.IssueType != "Bug" {
				t.Fatal(l)
			}
		}
	}
	if !found {
		t.Fatal("PROJ-100 link missing")
	}
	if len(issue.Comments) != 1 || issue.Comments[0].ID != "cmt-1" || issue.Comments[0].Author != "Charlie Dev" || !strings.Contains(issue.Comments[0].BodyMD, "Confirmed on iOS 17") {
		t.Fatal(issue.Comments)
	}
	if len(issue.History) != 1 || issue.History[0].Author != "Alice Smith" || len(issue.History[0].Items) != 1 || issue.History[0].Items[0].Field != "status" || issue.History[0].Items[0].From != "To Do" || issue.History[0].Items[0].To != "In Progress" {
		t.Fatal(issue.History)
	}
}
func TestSourceJiraEstimates(t *testing.T) {
	for _, c := range []struct{ raw, want string }{{`{"key":"PROJ-10","fields":{"summary":"Estimate via story points","status":{"name":"To Do"},"issuetype":{"name":"Story"},"customfield_10016":5.0},"changelog":{"histories":[]}}`, "5 pts"}, {`{"key":"PROJ-11","fields":{"summary":"Estimate via timetracking","status":{"name":"To Do"},"issuetype":{"name":"Task"},"timetracking":{"originalEstimate":"1d 2h"}},"changelog":{"histories":[]}}`, "1d 2h"}} {
		body, e := issueJSON([]byte(c.raw))
		if e != nil {
			t.Fatal(e)
		}
		issue := ParseIssueFull(body, map[string]any{"customfield_10016": "Story Points"}, "https://jira.example.com")
		if issue.Estimate == nil || *issue.Estimate != c.want {
			t.Fatal(issue.Estimate)
		}
	}
}
func TestSourceJiraStringifyValue(t *testing.T) {
	for _, c := range []struct {
		v    any
		want string
	}{{"hello", "hello"}, {json.Number("42"), "42"}, {true, "true"}, {nil, ""}, {map[string]any{"displayName": "High", "id": "2"}, "High"}, {map[string]any{"name": "Critical", "id": "1"}, "Critical"}} {
		if got := StringifyValue(c.v); got != c.want {
			t.Fatal(got, c.want)
		}
	}
	got := StringifyValue([]any{map[string]any{"name": "Alpha"}, map[string]any{"name": "Beta"}})
	if !strings.Contains(got, "Alpha") || !strings.Contains(got, "Beta") {
		t.Fatal(got)
	}
}
func TestSourceJiraEditmeta(t *testing.T) {
	raw, e := os.ReadFile("testdata/source-jira-editmeta.json")
	if e != nil {
		t.Fatal(e)
	}
	body, e := issueJSON(raw)
	if e != nil {
		t.Fatal(e)
	}
	fields := parseEditmeta(body)
	byKey := map[string]EditableField{}
	var names []string
	for _, f := range fields {
		byKey[f.Key] = f
		names = append(names, f.Name)
	}
	for _, key := range []string{"summary", "assignee", "issuelinks"} {
		if _, ok := byKey[key]; ok {
			t.Fatal(key)
		}
	}
	for _, key := range []string{"customfield_10016", "customfield_10020", "labels", "priority"} {
		if _, ok := byKey[key]; !ok {
			t.Fatal(key)
		}
	}
	if strings.Join(names, ",") != "Labels,Priority,Severity,Story Points" {
		t.Fatal(names)
	}
	sp := byKey["customfield_10016"]
	if sp.SchemaType != "number" || len(sp.AllowedValues) != 0 {
		t.Fatal(sp)
	}
	severity := byKey["customfield_10020"]
	if severity.SchemaType != "option" || !severity.Required || len(severity.AllowedValues) != 2 || severity.AllowedValues[0].ID != "1" || severity.AllowedValues[0].Label != "Critical" {
		t.Fatal(severity)
	}
	labels := byKey["labels"]
	if labels.SchemaType != "array" || labels.Items == nil || *labels.Items != "string" || len(labels.AllowedValues) != 0 {
		t.Fatal(labels)
	}
	p := byKey["priority"]
	if len(p.AllowedValues) == 0 || p.AllowedValues[0].ID != "3" || p.AllowedValues[0].Label != "High" {
		t.Fatal(p)
	}
	for _, body := range []any{map[string]any{}, map[string]any{"fields": map[string]any{}}} {
		if got := parseEditmeta(body); len(got) != 0 {
			t.Fatal(got)
		}
	}
}
