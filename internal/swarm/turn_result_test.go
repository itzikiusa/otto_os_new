package swarm

import (
	"encoding/json"
	"testing"
)

func TestSourceTurnResultFullValuePredicateAliasesAndNestedSequence(t *testing.T) {
	raw := `{} {"status":"invalid"} {"status":"done","handoffs":[{"to":"QA","brief":"test"}],"reviews_requested":[{"of_artifact":"build","reviewer_role":"Lead"}],"subtasks":[["work","description",null,null,["first"]]],"artifacts":[["file",null,null,"report"]]}`
	v := ParseTurnResult(raw)
	if v == nil || v.Status != "done" || len(v.Handoffs) != 1 || v.Handoffs[0].ToRole != "QA" || len(v.Reviews) != 1 || v.Reviews[0].Of != "build" || len(v.Subtasks) != 1 || v.Subtasks[0].DependsOnTitles[0] != "first" || v.Concerns == nil {
		t.Fatal(v)
	}
	for _, raw := range []string{`{"status":"done","handoffs":null}`, `{"status":"done","handoffs":[{"to":"one","to_role":"two"}]}`, `{"status":"done","unknown":"\ud800"}`, `{"status":"done","artifacts":[{"path":123}]}`, `{"status":"done","summary":null} {"status":"done"}`} {
		if ParseTurnResult(raw) != nil {
			t.Fatal("accepted invalid first matching Value", raw)
		}
	}
	v = ParseTurnResult(`{"status":"done","status":"blocked"}`)
	if v == nil || v.Status != "blocked" {
		t.Fatal("source Value duplicate", v)
	}
	b, e := json.Marshal(ParseTurnResult(`{"status":"done"}`))
	if e != nil {
		t.Fatal(e)
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(b, &fields)
	for _, key := range []string{"artifacts", "handoffs", "reviews", "subtasks", "concerns"} {
		if string(fields[key]) != "[]" {
			t.Fatal("Vec serialized null", string(b))
		}
	}
}
