package runtime

import (
	"context"
	"fmt"
	"math"
	"otto/internal/chronotime"
	"otto/internal/swarmrepo"
)

func fixedBudgetUSD(value float64) string {
	if math.IsInf(value, 1) {
		return "inf"
	}
	if math.IsInf(value, -1) {
		return "-inf"
	}
	return fmt.Sprintf("%.2f", value)
}
func swarmBudgetReason(row swarmrepo.Swarm, spend swarmrepo.SwarmSpend, now chronotime.Time) *string {
	if row.MaxCostUSD != nil && spend.CostUSD >= *row.MaxCostUSD {
		return valuePointer(fmt.Sprintf("cost budget reached ($%s/$%s)", fixedBudgetUSD(spend.CostUSD), fixedBudgetUSD(*row.MaxCostUSD)))
	}
	if row.MaxRuntimeSecs != nil && row.RunStartedAt != nil {
		elapsed := max(int64(0), now.Sub(*row.RunStartedAt).NumSeconds())
		if elapsed >= *row.MaxRuntimeSecs {
			return valuePointer(fmt.Sprintf("runtime budget reached (%ds/%ds)", elapsed, *row.MaxRuntimeSecs))
		}
	}
	if row.MaxTotalRuns != nil && spend.TotalRuns >= *row.MaxTotalRuns {
		return valuePointer(fmt.Sprintf("run budget reached (%d/%d runs)", spend.TotalRuns, *row.MaxTotalRuns))
	}
	return nil
}
func (h *Host) budgetExceeded(ctx context.Context, row swarmrepo.Swarm) *string {
	if row.MaxCostUSD == nil && row.MaxRuntimeSecs == nil && row.MaxTotalRuns == nil {
		return nil
	}
	spend, e := h.options.Repository.SwarmSpend(ctx, row.ID)
	if e != nil {
		return nil
	}
	return swarmBudgetReason(row, spend, chronotime.Now())
}
func (h *Host) IsOverBudget(parent context.Context, id string) bool {
	ctx, release, e := h.admitOperation(parent)
	if e != nil {
		return true
	}
	defer release()
	row, e := h.options.Repository.GetSwarm(ctx, id)
	if e != nil {
		return true
	}
	if row.Status == "paused" || h.budgetExceeded(ctx, row) != nil {
		return true
	}
	blocked, _ := h.BudgetBlocked(ctx, row.WorkspaceID)
	return blocked
}
