package dbviewer

import (
	"context"
	"otto/internal/core"
	"strings"
	"testing"
)

func TestMultiRunPlanRedisRendersAllValuesAndGuardsWithoutNativeIO(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	ctx := context.Background()
	_, e := s.pool.Writer.Exec(`UPDATE connections SET name='cache',environment='prod' WHERE id=?`, c.ID)
	mustOK(t, e)
	plan := mustValue(s.MultiRunPlan(ctx, "root", MultiRunSpec{Statement: "SET :key :value", Targets: []MultiRunTarget{{ConnectionID: c.ID}}, Params: []MultiRunParam{{Name: "key", Values: []string{"a", "b"}, Type: "string", Escape: true}, {Name: "value", Values: []string{"1"}, Type: "number", Escape: true}}}))
	if len(plan.Runs) != 2 || plan.Runs[0].Statement != `SET "a" 1` || plan.Runs[1].Statement != `SET "b" 1` || plan.WriteCount != 2 || !plan.NeedsConfirm || plan.Targets[0].Cluster != nil || plan.PlanHash != MultiRunPlanHash(plan.Targets, plan.Runs) {
		t.Fatal(plan)
	}
	readonly := mustValue(s.MultiRunPlan(ctx, "root", MultiRunSpec{Statement: "SET x y", Targets: []MultiRunTarget{{ConnectionID: c.ID}}, ReadOnly: true}))
	if readonly.NeedsConfirm || len(readonly.Warnings) != 1 || !strings.Contains(readonly.Warnings[0], "1 run(s)") {
		t.Fatal(readonly)
	}
	keys := mustValue(s.MultiRunPlan(ctx, "root", MultiRunSpec{Statement: "KEYS *", Targets: []MultiRunTarget{{ConnectionID: c.ID}}}))
	if keys.WriteCount != 0 || !keys.NeedsConfirm {
		t.Fatal(keys)
	}
}
func TestMultiRunPlanValidationPrecedesNativeProbes(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	a := "kdb:003"
	b := "kdb:3"
	cases := []struct {
		spec   MultiRunSpec
		detail string
	}{
		{MultiRunSpec{}, "empty statement"},
		{MultiRunSpec{Statement: "GET x"}, "pick at least one target"},
		{MultiRunSpec{Statement: "GET x", Targets: make([]MultiRunTarget, 51)}, "at most 50"},
		{MultiRunSpec{Statement: "GET x", Targets: []MultiRunTarget{{ConnectionID: c.ID, Node: &a}, {ConnectionID: c.ID, Node: &b}}}, "listed twice"},
		{MultiRunSpec{Statement: "GET x", Targets: []MultiRunTarget{{ConnectionID: c.ID, ClusterMode: "custom"}}}, "cluster name must"},
		{MultiRunSpec{Statement: "GET :x", Targets: []MultiRunTarget{{ConnectionID: c.ID}}}, "no value for placeholder(s) :x"},
		{MultiRunSpec{Statement: "GET x", Targets: []MultiRunTarget{{ConnectionID: c.ID}}, Params: []MultiRunParam{{Name: "unused", Values: []string{"1", "2"}}}}, "not used by the script"},
	}
	for _, c := range cases {
		_, e := s.MultiRunPlan(context.Background(), "root", c.spec)
		assertErrorKind(t, e, core.Invalid, c.detail)
	}
	plan := mustValue(s.MultiRunPlan(context.Background(), "root", MultiRunSpec{Statement: "GET x", Targets: []MultiRunTarget{{ConnectionID: c.ID}}, Params: []MultiRunParam{{Name: "unused", Values: []string{"a"}}}}))
	if len(plan.Warnings) != 1 || plan.Warnings[0] != "parameter `unused` is not used by the script" {
		t.Fatal(plan)
	}
}

func TestMultiRunTargetLabelUsesDisplayScopeNotNodeEncoding(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	for _, tc := range []struct{ node, want string }{{"kdb:003", c.Name + " · db3"}, {"db:shop/table:t", c.Name + " · shop"}} {
		node := tc.node
		plan := mustValue(s.MultiRunPlan(context.Background(), "root", MultiRunSpec{Statement: "GET x", Targets: []MultiRunTarget{{ConnectionID: c.ID, Node: &node}}}))
		if plan.Targets[0].Label != tc.want {
			t.Fatal(plan.Targets[0].Label, tc.want)
		}
	}
}
