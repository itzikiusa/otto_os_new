package skilleval

import (
	"fmt"
	"otto/internal/skillmodel"
	"testing"
)

// validator_expansion_is_bounded_before_launch: all five original predicates.
func TestSourceValidatorExpansionIsBoundedBeforeLaunch(t *testing.T) {
	q := skillmodel.StartSkillEvalReq{Source: skillmodel.SkillSourceReq{Kind: "library", Reference: "skill"}, Task: "test", ImplCLI: "codex", Validations: []skillmodel.SkillEvalValidationCfg{{Name: "review", Criteria: "correctness", Providers: []string{"codex"}}}, Iterations: 10, ValidatorPasses: 3}
	if n, e := WorkUnits(q); e != nil || n != 50 {
		t.Fatal(n, e)
	}
	q.Validations[0].Providers = nil
	for i := 0; i < 16; i++ {
		q.Validations[0].Providers = append(q.Validations[0].Providers, fmt.Sprintf("provider-%d", i))
	}
	if n, e := WorkUnits(q); e != nil || n != 500 {
		t.Fatal(n, e)
	}
	q.Validations[0].Providers = append(q.Validations[0].Providers, "provider-16")
	if _, e := WorkUnits(q); e == nil {
		t.Fatal("17 validators accepted")
	}
	q.Validations[0].Providers = make([]string, 1000)
	for i := range q.Validations[0].Providers {
		q.Validations[0].Providers[i] = "codex"
	}
	if _, e := WorkUnits(q); e == nil {
		t.Fatal("1000 duplicate providers accepted")
	}
	q.Validations[0].Providers = []string{" "}
	if _, e := WorkUnits(q); e == nil {
		t.Fatal("blank provider accepted")
	}
}
