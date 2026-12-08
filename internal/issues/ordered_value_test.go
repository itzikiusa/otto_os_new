package issues

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDaemonValueOrderFirstStoryPointAndStableTies(t *testing.T) {
	body, e := issueJSON([]byte(`{"key":"P-1","fields":{"z":1.0,"a":2.0}}`))
	if e != nil {
		t.Fatal(e)
	}
	names, e := issueJSON([]byte(`{"z":"Story Points","a":"Story Points"}`))
	if e != nil {
		t.Fatal(e)
	}
	issue := ParseIssueFull(body, names, "site")
	if issue.Estimate == nil || *issue.Estimate != "1 pts" {
		t.Fatalf("source preserve_order first field: %+v", issue.Estimate)
	}
	if len(issue.Fields) != 2 || issue.Fields[0].Key != "z" || issue.Fields[1].Key != "a" {
		t.Fatalf("source stable equal-name sort retains ingress order: %+v", issue.Fields)
	}
}
func TestDaemonValueCompactInsertionAndDuplicateReplacement(t *testing.T) {
	v, e := issueJSON([]byte(`{"z":1,"a":2,"z":3}`))
	if e != nil {
		t.Fatal(e)
	}
	if got := StringifyValue(v); got != `{"z":3,"a":2}` {
		t.Fatalf("source IndexMap replacement retains position: %s", got)
	}
	v, e = issueJSON([]byte(`{"z":"<>&\u2028","a":9007199254740993}`))
	if e != nil {
		t.Fatal(e)
	}
	got := issueCompactValue(v)
	if !strings.HasPrefix(got, `{"z":`) || !strings.Contains(got, "<>&\u2028") || !strings.Contains(got, "9007199254740993") {
		t.Fatalf("source scalar/order: %q", got)
	}
}
func TestDaemonEditmetaEqualNamesPreserveIngressOrder(t *testing.T) {
	v, e := issueJSON([]byte(`{"fields":{"z":{"name":"same"},"a":{"name":"same"}}}`))
	if e != nil {
		t.Fatal(e)
	}
	got := parseEditmeta(v)
	if len(got) != 2 || got[0].Key != "z" || got[1].Key != "a" {
		t.Fatal(got)
	}
}
func TestCreateIssueExtraFieldsRetainDaemonOrder(t *testing.T) {
	var req CreateIssueReq
	if e := json.Unmarshal([]byte(`{"project_key":"P","issue_type":"Task","summary":"s","fields":{"z":1,"a":2,"z":3}}`), &req); e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(req.Fields)
	if e != nil || string(raw) != `{"z":3,"a":2}` {
		t.Fatalf("source extra-field order %s err%v", raw, e)
	}
}
