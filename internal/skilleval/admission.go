package skilleval

import (
	"otto/internal/core"
	"otto/internal/skillmodel"
	"strings"
)

// WorkUnits applies the source admission limits before the score-only shortcut.
func WorkUnits(q skillmodel.StartSkillEvalReq) (uint64, error) {
	var expanded uint64
	names := map[string]bool{}
	for _, v := range q.Validations {
		name := strings.TrimSpace(v.Name)
		if name == "" || names[name] {
			return 0, core.Error{Kind: core.Invalid, Detail: "validation names must be non-empty and unique"}
		}
		names[name] = true
		providers := map[string]bool{}
		for _, p := range v.Providers {
			p = strings.TrimSpace(p)
			if p == "" || providers[p] {
				return 0, core.Error{Kind: core.Invalid, Detail: "validation providers must be non-empty and unique"}
			}
			providers[p] = true
		}
		n := uint64(len(v.Providers))
		if n == 0 {
			n = 1
		}
		if ^uint64(0)-expanded < n {
			expanded = ^uint64(0)
		} else {
			expanded += n
		}
	}
	if q.Iterations > 10 || expanded > 16 {
		return 0, core.Error{Kind: core.Invalid, Detail: "an evaluation allows at most 10 iterations and 16 expanded validators"}
	}
	if strings.TrimSpace(q.Mode) == "score_only" {
		return 1, nil
	}
	iterations := uint64(q.Iterations)
	if iterations == 0 {
		iterations = 1
	}
	passes := uint64(q.ValidatorPasses)
	if passes < 1 {
		passes = 1
	}
	if passes > 3 {
		passes = 3
	}
	return iterations * (2 + expanded*passes), nil
}
