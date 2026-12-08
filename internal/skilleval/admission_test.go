package skilleval

import (
	"otto/internal/skillmodel"
	"strings"
	"testing"
)

func TestSourceEvalWorkUnitsValidateBeforeScoreOnlyShortcut(t *testing.T) {
	req := skillmodel.StartSkillEvalReq{Iterations: 2, ValidatorPasses: 3, Validations: []skillmodel.SkillEvalValidationCfg{{Name: "review", Providers: []string{"claude", "codex"}}}}
	n, e := WorkUnits(req)
	if e != nil || n != 16 {
		t.Fatal(n, e)
	}
	req.Iterations = 0
	req.ValidatorPasses = 0
	n, e = WorkUnits(req)
	if e != nil || n != 4 {
		t.Fatal(n, e)
	}
	req.Mode = "score_only"
	n, e = WorkUnits(req)
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	req.Validations = append(req.Validations, skillmodel.SkillEvalValidationCfg{Name: " review "})
	if _, e = WorkUnits(req); e == nil || !strings.Contains(e.Error(), "validation names must be non-empty and unique") {
		t.Fatal(e)
	}
	req.Validations = []skillmodel.SkillEvalValidationCfg{{Name: "x", Providers: []string{"a", " a "}}}
	if _, e = WorkUnits(req); e == nil || !strings.Contains(e.Error(), "validation providers must be non-empty and unique") {
		t.Fatal(e)
	}
	req.Validations = nil
	req.Iterations = 11
	if _, e = WorkUnits(req); e == nil || !strings.Contains(e.Error(), "at most 10 iterations and 16 expanded validators") {
		t.Fatal(e)
	}
	req.Iterations = 1
	req.Validations = []skillmodel.SkillEvalValidationCfg{{Name: "x"}}
	for i := 0; i < 17; i++ {
		req.Validations[0].Providers = append(req.Validations[0].Providers, strings.Repeat("a", i+1))
	}
	if _, e = WorkUnits(req); e == nil {
		t.Fatal("expanded validator cap ignored")
	}
}
