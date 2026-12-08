package mission

import (
	"context"
	"errors"
	"otto/internal/events"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/usage/budget"
	"otto/internal/usage/reportmodel"
	"path/filepath"
	"testing"
)

type missionTotals struct {
	rows []reportmodel.SessionTotals
	err  error
}

func (m *missionTotals) SessionTotals(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error) {
	return m.rows, m.err
}
func (m *missionTotals) SessionTotalsForBudget(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error) {
	return m.rows, m.err
}
func (m *missionTotals) SessionTotalsBackground(context.Context, uint32, bool) ([]reportmodel.SessionTotals, bool) {
	return m.rows, m.err == nil
}
func TestMissionBudgetUsesActualSharedGateGlobalRowsAndBestEffortMissingConfig(t *testing.T) {
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	bus, e := events.NewBus(8)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	m := sessionmanager.New(sessionsrepo.New(s), bus, nil, sessionmanager.Options{Home: t.TempDir(), DataDir: t.TempDir(), Isolated: true})
	totals := &missionTotals{rows: []reportmodel.SessionTotals{{WorkspaceID: "elsewhere", Provider: "claude", CostUSD: 8}, {WorkspaceID: "other", Provider: "codex", CostUSD: 12}}}
	gate, e := budget.New(s, totals)
	if e != nil {
		t.Fatal(e)
	}
	service, e := New(s, m, gate)
	if e != nil {
		t.Fatal(e)
	}
	v := service.build(ctx, "scratch")
	if len(v.BudgetWarn) != 0 {
		t.Fatal(v.BudgetWarn)
	}
	cfg := budget.Config{Workspaces: []budget.WorkspaceBudget{{WorkspaceID: "elsewhere", MonthlyUSD: 10}, {WorkspaceID: "under", MonthlyUSD: 10}}, Providers: []budget.ProviderBudget{{Provider: "codex", MonthlyUSD: 10}}}
	if e = gate.SaveConfig(ctx, cfg); e != nil {
		t.Fatal(e)
	}
	v = service.build(ctx, "scratch")
	if len(v.BudgetWarn) != 2 || v.BudgetWarn[0].ID != "elsewhere" || v.BudgetWarn[0].Title != "elsewhere budget: $8.00 / $10.00" || v.BudgetWarn[0].Status != "warning" || *v.BudgetWarn[0].CostUSD != 8 || v.BudgetWarn[1].Title != "codex budget: $12.00 / $10.00" || v.BudgetWarn[1].Status != "exceeded" || v.BudgetWarn[1].AgeSecs != 0 {
		t.Fatal(v.BudgetWarn)
	}
	totals.err = errors.New("isolated spend failure")
	v = service.build(ctx, "scratch")
	if len(v.BudgetWarn) != 0 {
		t.Fatal(v.BudgetWarn)
	}
	if _, e = s.Writer.Exec(`UPDATE settings SET value_json='broken' WHERE key='usage_budgets'`); e != nil {
		t.Fatal(e)
	}
	v = service.build(ctx, "scratch")
	if len(v.BudgetWarn) != 0 {
		t.Fatal(v.BudgetWarn)
	}
}
