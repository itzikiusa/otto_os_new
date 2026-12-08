package budget

import (
	"fmt"
	"math"
	"otto/internal/usage/reportmodel"
)

func rows(cfg Config, totals []reportmodel.SessionTotals) []Row {
	byWS := map[string]float64{}
	byProvider := map[string]float64{}
	for _, t := range totals {
		byWS[t.WorkspaceID] += t.CostUSD
		byProvider[t.Provider] += t.CostUSD
	}
	out := make([]Row, 0, len(cfg.Workspaces)+len(cfg.Providers))
	for _, b := range cfg.Workspaces {
		if b.MonthlyUSD <= 0 {
			continue
		}
		out = append(out, makeRow("workspace", b.WorkspaceID, nil, b.MonthlyUSD, byWS[b.WorkspaceID]))
	}
	for _, b := range cfg.Providers {
		if b.MonthlyUSD <= 0 {
			continue
		}
		label := b.Provider
		out = append(out, makeRow("provider", b.Provider, &label, b.MonthlyUSD, byProvider[b.Provider]))
	}
	return out
}
func makeRow(scope, key string, label *string, limit, spent float64) Row {
	used := 0.0
	if limit > 0 {
		used = spent / limit
	}
	return Row{scope, key, label, limit, spent, used, used >= 0.8, used >= 1}
}
func verdictFrom(cfg Config, totals []reportmodel.SessionTotals, workspace, provider string) Verdict {
	if !cfg.Enforce {
		return Verdict{}
	}
	for _, r := range rows(cfg, totals) {
		if ((r.Scope == "workspace" && r.Key == workspace) || (r.Scope == "provider" && r.Key == provider)) && r.Exceeded {
			reason := fmt.Sprintf("%s budget exceeded: $%s spent of $%s cap over %dd", r.Scope, fixedUSD(r.SpentUSD), fixedUSD(r.LimitUSD), BudgetWindow(cfg))
			return Verdict{cfg.BlockOnExceed, true, &reason}
		}
	}
	return Verdict{}
}

// fixedUSD is verified against the std::fmt Rust bit-pattern oracle.
func fixedUSD(value float64) string {
	if math.IsInf(value, 1) {
		return "inf"
	}
	if math.IsInf(value, -1) {
		return "-inf"
	}
	return fmt.Sprintf("%.2f", value)
}
