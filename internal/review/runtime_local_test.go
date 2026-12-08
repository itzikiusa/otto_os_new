//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"encoding/json"
	"otto/internal/usage/budget"
	"otto/internal/usage/reportmodel"
	"strings"
	"testing"
)

type unreadReviewTotals struct{ t *testing.T }

func (v unreadReviewTotals) SessionTotals(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error) {
	v.t.Fatal("blocked review read spend")
	return nil, nil
}
func (v unreadReviewTotals) SessionTotalsForBudget(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error) {
	v.t.Fatal("unreadable budget must block before spend/Git")
	return nil, nil
}
func (v unreadReviewTotals) SessionTotalsBackground(context.Context, uint32, bool) ([]reportmodel.SessionTotals, bool) {
	v.t.Fatal("blocked review scheduled spend")
	return nil, false
}
func TestRuntimeLocalLaunchUsesActualBudgetBeforeGitOrReviewCreation(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	repo, e := r.o.GitStore.GetRepo(ctx, q.RepoID)
	must(t, e)
	budgets, e := budget.New(r.o.Reviews.store, unreadReviewTotals{t})
	must(t, e)
	must(t, r.o.Settings.Put(ctx, budget.SettingsKey, json.RawMessage(`{"enforce":null}`)))
	_, e = r.StartLocalReview(ctx, repo, "main", budgets)
	if e == nil || !strings.Contains(e.Error(), "Budget exceeded — review blocked: Budget settings unavailable") {
		t.Fatal(e)
	}
	rows, e := r.o.Reviews.ListForPR(ctx, repo.ID, 0)
	must(t, e)
	if len(rows) != 0 || r.o.Manager.LiveCount() != 0 {
		t.Fatal("blocked budget created local review/agent", rows)
	}
	_, e = r.StartLocalReview(ctx, repo, "main", nil)
	if e == nil {
		t.Fatal("missing actual budget service accepted")
	}
}
