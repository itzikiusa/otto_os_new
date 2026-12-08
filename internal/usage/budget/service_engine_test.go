package budget_test

import (
	"context"
	"otto/internal/state/testfixture"
	"otto/internal/usage"
	"otto/internal/usage/budget"
	"strings"
	"testing"
)

// The unavailable reader is the actual usage Engine, not a successful fake.
// No ClickHouse handle exists, so these calls cannot start a process or dial.
func TestActualUnavailableEngineAdmissionSourceBranches(t *testing.T) {
	ctx := context.Background()
	pool, e := testfixture.New(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	store, _, e := pool.Clone(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	svc, e := budget.New(store, &usage.Engine{})
	if e != nil {
		t.Fatal(e)
	}
	cfg := budget.Config{Enforce: true, BlockOnExceed: true, Workspaces: []budget.WorkspaceBudget{{WorkspaceID: "budget-ws", MonthlyUSD: 10}}}
	save := func() {
		t.Helper()
		if e := svc.SaveConfig(ctx, cfg); e != nil {
			t.Fatal(e)
		}
	}
	save()
	v := svc.CheckBudget(ctx, "budget-ws", "codex")
	if !v.Blocked {
		t.Fatal(v)
	}
	if v.Exceeded {
		t.Fatal(v)
	}
	if v.Reason == nil || !strings.Contains(*v.Reason, "unavailable") {
		t.Fatal(v)
	}
	if svc.CheckBudget(ctx, "other-ws", "codex").Blocked {
		t.Fatal("other workspace")
	}
	cfg.BlockOnExceed = false
	save()
	if svc.CheckBudget(ctx, "budget-ws", "codex").Blocked {
		t.Fatal("warn only")
	}
	cfg.BlockOnExceed = true
	cfg.Enforce = false
	save()
	if svc.CheckBudget(ctx, "budget-ws", "codex").Blocked {
		t.Fatal("disabled")
	}
	cfg.Enforce = true
	cfg.Workspaces[0].MonthlyUSD = 0
	save()
	if svc.CheckBudget(ctx, "budget-ws", "codex").Blocked {
		t.Fatal("zero cap")
	}
	cfg.Providers = []budget.ProviderBudget{{Provider: "codex", MonthlyUSD: 10}}
	save()
	if !svc.CheckBudget(ctx, "other-ws", "codex").Blocked {
		t.Fatal("provider")
	}
	if svc.CheckBudget(ctx, "other-ws", "grok").Blocked {
		t.Fatal("other provider")
	}
	preview := svc.Status(ctx, cfg)
	if preview.SpendUnavailable || len(preview.Rows) != 1 || preview.Rows[0].SpentUSD != 0 {
		t.Fatal(preview)
	}
	if _, ok := svc.StatusBackground(ctx, cfg); ok {
		t.Fatal("actual unavailable engine became measured zero")
	}
}
