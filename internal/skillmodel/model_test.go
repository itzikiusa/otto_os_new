package skillmodel

import (
	"encoding/json"
	"testing"
)

func TestSourceReviewDTORequiredFieldsAndDefaults(t *testing.T) {
	var v SkillReviewAgent
	if e := json.Unmarshal([]byte(`{"name":"reviewer","provider":"claude","model":"","status":"pending","note":""}`), &v); e != nil {
		t.Fatal(e)
	}
	if v.SessionID != nil || v.Findings == nil || len(v.Findings) != 0 {
		t.Fatalf("%+v", v)
	}
	for _, raw := range []string{`{}`, `{"name":null,"provider":"claude","model":"","status":"pending","note":""}`, `{"name":"r","provider":"c","model":"","status":"pending","note":"","findings":null}`, `{"name":"r","name":"x","provider":"c","model":"","status":"pending","note":""}`} {
		if e := json.Unmarshal([]byte(raw), &v); e == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
func TestSourceEvalConfigDefaultsAndIntegerBounds(t *testing.T) {
	var v StartSkillEvalReq
	e := json.Unmarshal([]byte(`{"source":{"kind":"library","reference":"x"},"task":"t","impl_cli":"claude","validations":[],"iterations":4294967295}`), &v)
	if e != nil {
		t.Fatal(e)
	}
	if v.Iterations != ^uint32(0) || v.ValidatorPasses != 1 || v.Mode != "" || v.Improver != nil {
		t.Fatalf("%+v", v)
	}
	if e = json.Unmarshal([]byte(`{"source":{"kind":"library","reference":"x"},"task":"t","impl_cli":"claude","validations":[],"iterations":4294967296}`), &v); e == nil {
		t.Fatal("u32 overflow accepted")
	}
	var c SkillEvalConfig
	if e = json.Unmarshal([]byte(`{"validations":[],"improver":{"provider":"claude"}}`), &c); e != nil {
		t.Fatal(e)
	}
	if c.Iterations != 2 || c.ValidatorPasses != 1 || c.PromoteMinScore != 80 || !c.RequireProofPass || c.Weights.Tests != .35 {
		t.Fatalf("%+v", c)
	}
}
func TestSourceDTOEmptyVectorsAndFloatKinds(t *testing.T) {
	v := SkillReviewSummary{Verdict: "Ready", AverageScore: 5}
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	want := `{"verdict":"Ready","average_score":5.0,"scorecard":[],"findings":[],"patch_plan":[]}`
	if string(b) != want {
		t.Fatalf("got %s want %s", b, want)
	}
}
