package budget

import (
	"otto/internal/usage/reportmodel"
	"testing"
)

func spend(ws, provider string, usd float64) reportmodel.SessionTotals {
	return reportmodel.SessionTotals{SessionID: ws + "-" + provider, WorkspaceID: ws, Provider: provider, CostUSD: usd}
}
func wsCap(ws string, usd float64, block bool) Config {
	return Config{Enforce: true, BlockOnExceed: block, Workspaces: []WorkspaceBudget{{ws, usd}}}
}
func TestSourceSpendExactlyAtTheCapIsExceededAndBlocksOnlyWhenAsked(t *testing.T) {
	totals := []reportmodel.SessionTotals{spend("a", "codex", 6), spend("a", "grok", 4)}
	v := verdictFrom(wsCap("a", 10, true), totals, "a", "codex")
	if !v.Exceeded || !v.Blocked {
		t.Fatal(v)
	}
	if v.Reason == nil || *v.Reason != "workspace budget exceeded: $10.00 spent of $10.00 cap over 30d" {
		t.Fatal(v)
	}
	v = verdictFrom(wsCap("a", 10, false), totals, "a", "codex")
	if !v.Exceeded || v.Blocked {
		t.Fatal(v)
	}
	v = verdictFrom(wsCap("a", 10.01, true), totals, "a", "codex")
	if v.Exceeded || v.Blocked {
		t.Fatal(v)
	}
}
func TestSourceTheWarningLineIsEightyPercent(t *testing.T) {
	cfg := wsCap("a", 100, true)
	if rows(cfg, []reportmodel.SessionTotals{spend("a", "codex", 79)})[0].Warning {
		t.Fatal("79%")
	}
	r := rows(cfg, []reportmodel.SessionTotals{spend("a", "codex", 80)})[0]
	if !r.Warning || r.Exceeded {
		t.Fatal(r)
	}
}
func TestSourceAnotherWorkspacesOverspendLeavesThisOneUnblocked(t *testing.T) {
	cfg := wsCap("a", 10, true)
	cfg.Workspaces = append(cfg.Workspaces, WorkspaceBudget{"b", 10})
	totals := []reportmodel.SessionTotals{spend("a", "codex", 50), spend("b", "codex", 1)}
	if !verdictFrom(cfg, totals, "a", "codex").Blocked {
		t.Fatal("a")
	}
	b := verdictFrom(cfg, totals, "b", "codex")
	if b.Blocked || b.Exceeded {
		t.Fatal(b)
	}
}
func TestSourceAProviderCapBlocksThatProviderOnly(t *testing.T) {
	cfg := Config{Enforce: true, BlockOnExceed: true, Providers: []ProviderBudget{{"codex", 5}}}
	totals := []reportmodel.SessionTotals{spend("a", "codex", 3), spend("b", "codex", 2)}
	v := verdictFrom(cfg, totals, "a", "codex")
	if !v.Blocked {
		t.Fatal(v)
	}
	if v.Reason == nil || len(*v.Reason) < 24 || (*v.Reason)[:24] != "provider budget exceeded" {
		t.Fatal(v)
	}
	if verdictFrom(cfg, totals, "a", "grok").Blocked {
		t.Fatal("grok")
	}
}
func TestSourceEnforcementOffNeverBlocks(t *testing.T) {
	cfg := wsCap("a", 1, true)
	cfg.Enforce = false
	v := verdictFrom(cfg, []reportmodel.SessionTotals{spend("a", "codex", 999)}, "a", "codex")
	if v.Blocked || v.Exceeded || v.Reason != nil {
		t.Fatal(v)
	}
}
func TestRowsOrderDuplicatesAndNoSessionDedup(t *testing.T) {
	cfg := Config{Enforce: true, BlockOnExceed: true, WindowDays: 5000, Workspaces: []WorkspaceBudget{{"a", 6}, {"a", 4}, {"z", 0}, {"z", -1}}, Providers: []ProviderBudget{{"codex", 3}, {"codex", 4}}}
	totals := []reportmodel.SessionTotals{spend("a", "codex", 2), spend("a", "codex", 2)}
	r := rows(cfg, totals)
	if len(r) != 4 || r[0].SpentUSD != 4 || r[1].LimitUSD != 4 || r[2].Scope != "provider" || r[2].Label == nil || *r[2].Label != "codex" || r[0].Label != nil {
		t.Fatal(r)
	}
	v := verdictFrom(cfg, totals, "a", "codex")
	if v.Reason == nil || *v.Reason != "workspace budget exceeded: $4.00 spent of $4.00 cap over 3650d" {
		t.Fatal(v)
	}
}
