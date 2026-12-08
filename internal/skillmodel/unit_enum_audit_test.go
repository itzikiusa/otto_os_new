package skillmodel

import (
	"encoding/json"
	"testing"
)

func TestAuditSourceUnitEnumMapSkillEvalStatus(t *testing.T) {
	base := SkillEvalSummary{Status: EvalDone}
	raw, e := json.Marshal(base)
	if e != nil {
		t.Fatal(e)
	}
	var baseline SkillEvalSummary
	if e = json.Unmarshal(raw, &baseline); e != nil {
		t.Fatalf("string baseline invalid: %v", e)
	}
	var fields map[string]json.RawMessage
	json.Unmarshal(raw, &fields)
	fields["status"] = json.RawMessage(`{"done":null}`)
	raw, e = json.Marshal(fields)
	if e != nil {
		t.Fatal(e)
	}
	var got SkillEvalSummary
	if e = json.Unmarshal(raw, &got); e != nil || got.Status != EvalDone {
		t.Fatalf("source-valid skill status rejected/lost: %v status%q", e, got.Status)
	}
}

func TestAuditSourceUnitEnumMapSkillStatusDirectShapesAndControls(t *testing.T) {
	for _, name := range []string{"running", "done", "error", "cancelled"} {
		for _, raw := range []string{`"` + name + `"`, `{"` + name + `":null}`} {
			var got SkillEvalStatus
			if e := json.Unmarshal([]byte(raw), &got); e != nil || string(got) != name {
				t.Fatal(raw, e, got)
			}
		}
	}
	for _, raw := range []string{`null`, `{"unknown":null}`, `{"done":true}`, `{"done":null,"done":null}`, `1`} {
		var got SkillEvalStatus
		if json.Unmarshal([]byte(raw), &got) == nil {
			t.Fatal("invalid status accepted", raw)
		}
	}
}
