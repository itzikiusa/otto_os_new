package dbviewer

import (
	"context"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"testing"
)

type planBoundary struct {
	*resolutionDriver
	statement string
	node      *string
	readonly  bool
	after     func()
}

func (d *planBoundary) QueryPlan(_ context.Context, cfg model.Config, statement string, node *string) (model.DBQueryPlan, error) {
	d.statement = statement
	d.node = node
	d.readonly = string(cfg.Params["__read_only_execution"]) == "true"
	if d.after != nil {
		d.after()
	}
	return model.DBQueryPlan{Engine: string(d.engine), Root: model.PlanNode{Op: "fixture plan"}}, nil
}
func TestQueryPlanNativeDelegationCanonicalNodeAndFreshAccess(t *testing.T) {
	s, _, c, base := resolutionFixture(t)
	driver := &planBoundary{resolutionDriver: base}
	s.registry.drivers[model.Redis] = driver
	result := mustValue(s.QueryPlan(context.Background(), c.ID, "alice", "GET key", testPtr("kdb:003/key:x")))
	if result.Root.Op != "fixture plan" || driver.statement != "GET key" || driver.node == nil || *driver.node != "kdb:3" {
		t.Fatal(result, driver.node)
	}
	// The source plan path has no Legacy human write-confirmation guard; the
	// engine wraps EXPLAIN, while governed access is checked separately.
	_ = mustValue(s.QueryPlan(context.Background(), c.ID, "alice", "DEL key", nil))
	driver.after = func() { _ = storePolicy(t, s.pool, policyFor(c.ID, "bob", []string{"discover", "db_query"}, nil)) }
	_, e := s.QueryPlan(context.Background(), c.ID, "alice", "GET key", nil)
	assertErrorKind(t, e, core.NotFound, "")
}
func TestQueryPlanActualRedisUnsupportedHasNoHistory(t *testing.T) {
	s, id, _ := queryFixture(t, false)
	_, e := s.QueryPlan(context.Background(), id, "alice", "GET key", nil)
	assertErrorKind(t, e, core.Invalid, "")
	if len(mustValue(s.repository.ListHistory(context.Background(), id, 10))) != 0 {
		t.Fatal("native plan created query history")
	}
}
func TestRenderPlanTextPreservesStringsAndCompactJSON(t *testing.T) {
	result := model.QueryResult{Rows: [][]any{{"plan", nil, true, map[string]any{"b": 2, "a": "<x>"}}}}
	if got := renderPlanText(result); got != "plan | null | true | {\"a\":\"<x>\",\"b\":2}\n" {
		t.Fatal(got)
	}
	if got := renderPlanText(model.QueryResult{}); got != "(empty plan)" {
		t.Fatal(got)
	}
}
