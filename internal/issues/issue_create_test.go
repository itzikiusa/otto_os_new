package issues

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func createFixture() CreateIssueReq {
	return CreateIssueReq{ProjectKey: "PRJ", IssueType: "Task", Summary: "Fix it"}
}
func TestSourceLocalChecksCoverSummaryAndLabels(t *testing.T) {
	r := createFixture()
	if p := LocalProblems(r); len(p) != 0 {
		t.Fatal(p)
	}
	r.Summary = "a\nb"
	r.Labels = []string{"ok", "has space", " "}
	p := LocalProblems(r)
	if len(p) != 2 || !strings.Contains(p[0], "single line") || !strings.Contains(p[1], `"has space"`) || !strings.Contains(p[1], `" "`) {
		t.Fatal(p)
	}
	r = createFixture()
	r.Summary = strings.Repeat("é", 255)
	if p := LocalProblems(r); len(p) != 0 {
		t.Fatal(p)
	}
	r.Summary += "x"
	if !strings.Contains(LocalProblems(r)[0], "256 characters") {
		t.Fatal(LocalProblems(r))
	}
	r = createFixture()
	r.ProjectKey = " "
	r.Summary = ""
	if len(LocalProblems(r)) != 2 {
		t.Fatal(LocalProblems(r))
	}
}
func TestSourceLinearRefusesJiraOnlyArgumentsByName(t *testing.T) {
	r := createFixture()
	if len(LinearProblems(r)) != 0 {
		t.Fatal(LinearProblems(r))
	}
	high := "High"
	r.Priority = &high
	r.Fields = orderedjson.New()
	r.Fields.Set("customfield_1", nil)
	if p := LinearProblems(r); len(p) != 1 || !strings.HasPrefix(p[0], "priority, fields are Jira-only") {
		t.Fatal(p)
	}
}
func TestSourceIssueVerificationEveryCheck(t *testing.T) {
	for _, c := range []struct {
		checks []VerificationCheck
		ok     bool
	}{{[]VerificationCheck{{OK: true}, {OK: true}}, true}, {[]VerificationCheck{{OK: true}, {OK: false}}, false}, {nil, false}} {
		if got := VerificationFromChecks(c.checks); got.OK != c.ok {
			t.Fatal(got)
		}
	}
}
func TestCreateIssueSerdeContract(t *testing.T) {
	for _, raw := range []string{`{"project_key":"P","issue_type":"Task","summary":"s","labels":null}`, `{"project_key":"P","issue_type":"Task","summary":"s","fields":null}`, `{"project_key":"P","project_key":"Q","issue_type":"Task","summary":"s"}`} {
		var r CreateIssueReq
		if e := json.Unmarshal([]byte(raw), &r); e == nil {
			t.Fatal(raw)
		}
	}
	var r CreateIssueReq
	if e := json.Unmarshal([]byte(`["P","Task","s"]`), &r); e != nil || r.Labels == nil || r.Fields == nil {
		t.Fatal(r, e)
	}
	if e := json.Unmarshal([]byte(`{"project_key":"P","issue_type":"Task","summary":"s","fields":{"x":9007199254740993}}`), &r); e != nil || issueCompactValue(issueValueAt(r.Fields, "x")) != "9007199254740993" {
		t.Fatal(r, e)
	}
}
