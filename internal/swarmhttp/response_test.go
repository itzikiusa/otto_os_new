package swarmhttp

import (
	"encoding/json"
	"math"
	"net/http/httptest"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"strings"
	"testing"
)

func TestSwarmResponsePreservesTypedF64AndMaterializedValues(t *testing.T) {
	one := 1.0
	negativeZero := math.Copysign(0, -1)
	nan := math.NaN()
	raw := json.RawMessage(`{"selected":8.016964310355092e-172,"float":1.0,"integer":1,"unsigned":18446744073709551615}`)
	for _, row := range []struct {
		value     any
		fragments []string
	}{
		{swarmrepo.SwarmGoal{TargetValue: &one, BlockValue: &negativeZero, Verdict: &raw}, []string{`"target_value":1.0`, `"block_value":-0.0`, string(raw)}},
		{swarmrepo.Swarm{MaxCostUSD: &one, Config: raw}, []string{`"max_cost_usd":1.0`, string(raw)}},
		{swarmrepo.SwarmRun{CostUSD: &nan, Result: &raw}, []string{`"cost_usd":null`, string(raw)}},
		{map[string]any{"goals": []swarmrepo.SwarmGoal{{TargetValue: &one}}, "detail": swarm.SwarmDetail{Counts: swarm.SwarmCounts{CostUSD: one}}}, []string{`"target_value":1.0`, `"cost_usd":1.0`}},
	} {
		out := httptest.NewRecorder()
		respond(out, 200, row.value)
		if out.Code != 200 {
			t.Fatal(out.Code, out.Body.String())
		}
		for _, fragment := range row.fragments {
			if !strings.Contains(out.Body.String(), fragment) {
				t.Fatalf("missing source fragment %s in %s", fragment, out.Body.String())
			}
		}
	}
}
