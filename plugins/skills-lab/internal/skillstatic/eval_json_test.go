package skillstatic

import (
	"strings"
	"testing"
)

func TestEvalJSONUsesMaterializedValues(t *testing.T) {
	dir := pkg(t, map[string]string{
		"SKILL.md":         head,
		"evals/evals.json": `{"cases":[1,2,3],"description":"negative","description":"\u0042LOAT SCript CONFLICT"}`,
	})
	hasCode(t, dir, "BAD_EVALS_JSON", false)
	hasCode(t, dir, "TOO_FEW_EVALS", false)
	hasCode(t, dir, "NO_NEGATIVE_EVAL", true)
	hasCode(t, dir, "NO_CONFLICT_EVAL", false)
	hasCode(t, dir, "NO_BLOAT_EVAL", false)
	hasCode(t, dir, "NO_SCRIPT_EVAL", false)
}

func TestEvalJSONKeepsSourceValueLimits(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		bad   bool
	}{
		{name: "last allowed depth", value: strings.Repeat("[", 127) + "0" + strings.Repeat("]", 127)},
		{name: "recursion limit", value: strings.Repeat("[", 128) + "0" + strings.Repeat("]", 128), bad: true},
		{name: "numeric overflow", value: "1e400", bad: true},
		{name: "trailing null byte", value: "null\x00", bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := pkg(t, map[string]string{"SKILL.md": head, "evals/evals.json": tc.value})
			hasCode(t, dir, "BAD_EVALS_JSON", tc.bad)
		})
	}
}
