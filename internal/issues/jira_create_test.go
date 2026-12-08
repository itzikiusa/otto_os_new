package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"strings"
	"sync/atomic"
	"testing"
)

func jiraCreateExpectation(t *testing.T) jiraCreateExpected {
	t.Helper()
	description, e := MarkdownToADF("# T\n\n| a | b |\n|---|---|\n| 1 | 2 |\n")
	if e != nil {
		t.Fatal(e)
	}
	parent := "PRJ-1"
	return jiraCreateExpected{project: "PRJ", typeID: "10001", typeName: "Task", summary: "Fix it", labels: []string{"b", "a"}, priority: &jiraCreatePriority{id: "2", name: "High"}, parent: &parent, description: description}
}
func jiraCreatedFixture(exp jiraCreateExpected) map[string]any {
	return map[string]any{"key": "PRJ-7", "fields": map[string]any{"project": map[string]any{"key": "PRJ"}, "issuetype": map[string]any{"id": "10001", "name": "Task"}, "summary": "Fix it", "labels": []any{"a", "b"}, "priority": map[string]any{"id": "2", "name": "High"}, "parent": map[string]any{"key": "PRJ-1"}, "description": orderedjson.Clone(map[string]any(exp.description.(ADFDocument)))}}
}
func TestSourceJiraCreatedFaithfulReadBack(t *testing.T) {
	exp := jiraCreateExpectation(t)
	checks := compareCreated("PRJ-7", exp, jiraCreatedFixture(exp))
	names := []string{}
	for _, c := range checks {
		names = append(names, c.Name)
		if !c.OK {
			t.Error(c)
		}
	}
	if strings.Join(names, ",") != "key,project,issue_type,summary,labels,priority,parent,description_structure,description_text" || !strings.Contains(checks[7].Detail, "table[2x2,header]") {
		t.Fatal(checks)
	}
}
func TestSourceJiraCreatedMismatchesBothSides(t *testing.T) {
	exp := jiraCreateExpectation(t)
	body := jiraCreatedFixture(exp)
	f := body["fields"].(map[string]any)
	f["labels"] = []any{"a"}
	f["priority"] = map[string]any{"id": "3", "name": "Low"}
	doc := adfObject(f["description"])
	table := adfObject(adfArray(doc["content"])[1])
	rows := adfArray(table["content"])
	table["content"] = rows[:len(rows)-1]
	v := VerificationFromChecks(compareCreated("PRJ-7", exp, body))
	if v.OK {
		t.Fatal(v)
	}
	bad := []VerificationCheck{}
	names := []string{}
	for _, c := range v.Checks {
		if !c.OK {
			bad = append(bad, c)
			names = append(names, c.Name)
		}
	}
	if strings.Join(names, ",") != "labels,priority,description_structure,description_text" || !strings.Contains(bad[1].Detail, "expected High, got Low") || !strings.Contains(bad[2].Detail, "sent table[2x2,header], stored table[1x2,header]") {
		t.Fatal(bad)
	}
}
func TestSourceJiraMissingStoredDescriptionLoud(t *testing.T) {
	exp := jiraCreateExpectation(t)
	body := jiraCreatedFixture(exp)
	body["fields"].(map[string]any)["description"] = nil
	found := false
	for _, c := range compareCreated("PRJ-7", exp, body) {
		if c.Name == "description_structure" {
			found = true
			if c.OK || !strings.Contains(c.Detail, "has none") {
				t.Fatal(c)
			}
		}
	}
	if !found {
		t.Fatal("missing check")
	}
}
func TestSourceJiraErrorsFlattenOneLine(t *testing.T) {
	v, e := issueJSON([]byte(`{"errorMessages":["bad"],"errors":{"customfield_1":"is required"}}`))
	if e != nil {
		t.Fatal(e)
	}
	if got := jiraErrorText(v); got != "bad; customfield_1: is required" {
		t.Fatal(got)
	}
	if got := jiraErrorText("plain"); got != "plain" {
		t.Fatal(got)
	}
}
func TestSourceJiraCreateMetaRefusedAndRetry(t *testing.T) {
	for _, c := range []struct {
		name     string
		statuses []int
		hits     int
	}{{"a_refused_token_on_createmeta_is_forbidden", []int{401}, 1}, {"a_403_on_createmeta_is_forbidden_not_missing", []int{403}, 1}, {"a_rate_limited_createmeta_read_is_retried", []int{429, 401}, 2}} {
		t.Run(c.name, func(t *testing.T) {
			var hits atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := int(hits.Add(1)) - 1
				if n >= len(c.statuses) {
					n = len(c.statuses) - 1
				}
				w.Header().Set("Retry-After", "0")
				status := c.statuses[n]
				if status != 429 {
					w.Header().Del("Retry-After")
				}
				w.WriteHeader(status)
			}))
			defer s.Close()
			_, e := NewJiraClient(s.URL, "e", "t").CreateIssueChecked(context.Background(), createFixture())
			var ce core.Error
			if !errors.As(e, &ce) || ce.Kind != core.Forbidden || hits.Load() != int32(c.hits) {
				t.Fatal(e, hits.Load())
			}
			if c.statuses[0] == 401 && !strings.Contains(ce.Detail, "update the token") {
				t.Fatal(e)
			}
			if c.statuses[0] == 403 && strings.Contains(e.Error(), "does not exist") {
				t.Fatal(e)
			}
		})
	}
}
func TestJiraCheckedCreatePrivateEndToEndAndNoUndo(t *testing.T) {
	var creates, deletes atomic.Int32
	var stored any
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			deletes.Add(1)
			t.Error("must never undo created issue")
		}
		switch {
		case strings.Contains(r.URL.Path, "/createmeta/") && strings.HasSuffix(r.URL.Path, "/issuetypes"):
			fmt.Fprint(w, `{"issueTypes":[{"id":"10001","name":"Task","subtask":false}],"isLast":true}`)
		case strings.Contains(r.URL.Path, "/createmeta/"):
			fmt.Fprint(w, `{"fields":[{"fieldId":"summary","required":true},{"fieldId":"description"},{"fieldId":"labels"},{"fieldId":"priority","allowedValues":[{"id":"2","name":"High"}]}]}`)
		case r.Method == "POST":
			creates.Add(1)
			raw := json.NewDecoder(r.Body)
			raw.UseNumber()
			var body map[string]any
			if e := raw.Decode(&body); e != nil {
				t.Error(e)
			}
			stored = body["fields"]
			fmt.Fprint(w, `{"key":"PRJ-7"}`)
		default:
			f := adfObject(stored)
			f["issuetype"] = map[string]any{"id": "10001", "name": "Task"}
			f["priority"] = map[string]any{"id": "3", "name": "Low"}
			json.NewEncoder(w).Encode(map[string]any{"key": "PRJ-7", "fields": f})
		}
	}))
	defer s.Close()
	req := createFixture()
	description, priority := "# Title", "High"
	req.Description = &description
	req.Priority = &priority
	req.Labels = []string{" label "}
	out, e := NewJiraClient(s.URL, "e", "t").CreateIssueChecked(context.Background(), req)
	if e != nil || out.Key != "PRJ-7" || out.Verification == nil || out.Verification.OK || creates.Load() != 1 || deletes.Load() != 0 {
		t.Fatal(out, e, creates.Load(), deletes.Load())
	}
	bad := []string{}
	for _, c := range out.Verification.Checks {
		if !c.OK {
			bad = append(bad, c.Name)
		}
	}
	if strings.Join(bad, ",") != "priority" {
		t.Fatal(out.Verification)
	}
}
