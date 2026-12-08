//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"encoding/json"
	"otto/internal/auth"
	"otto/internal/issues"
	"otto/internal/secrets"
	"otto/internal/usage/budget"
	"strings"
	"testing"
)

func reviewPRServices(t *testing.T, r *Runtime) PRServices {
	t.Helper()
	clients := issues.NewClientPool()
	t.Cleanup(func() { must(t, r.Close(context.Background())); clients.CloseIdleConnections() })
	return PRServices{Secrets: secrets.NewFileStore(t.TempDir()), Issues: issues.NewRepository(r.o.Reviews.store), Clients: clients}
}
func TestRuntimePRLaunchUsesActualBudgetBeforeCredentialReadAndRowCreation(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	repo, e := r.o.GitStore.GetRepo(ctx, q.RepoID)
	must(t, e)
	users, e := r.o.Users.List(ctx)
	must(t, e)
	caller := auth.Context{RealUser: users[0], EffectiveUser: users[0]}
	services := reviewPRServices(t, r)
	budgets, e := budget.New(r.o.Reviews.store, unreadReviewTotals{t})
	must(t, e)
	must(t, r.o.Settings.Put(ctx, budget.SettingsKey, json.RawMessage(`{"enforce":null}`)))
	_, e = r.StartPRReview(ctx, caller, repo, 9, StartReviewRequest{}, budgets, services)
	if e == nil || !strings.Contains(e.Error(), "Budget exceeded — review blocked") {
		t.Fatal(e)
	}
	rows, e := r.o.Reviews.ListForPR(ctx, repo.ID, 9)
	must(t, e)
	if len(rows) != 0 || r.o.Manager.LiveCount() != 0 {
		t.Fatal("blocked PR launch created work", rows)
	}
}
func TestRuntimePRLaunchRegistersCancelBeforeOwnedPreparation(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	repo, e := r.o.GitStore.GetRepo(ctx, q.RepoID)
	must(t, e)
	users, e := r.o.Users.List(ctx)
	must(t, e)
	caller := auth.Context{RealUser: users[0], EffectiveUser: users[0]}
	services := reviewPRServices(t, r)
	budgets, e := budget.New(r.o.Reviews.store, unreadReviewTotals{t})
	must(t, e)
	reached, proceed := make(chan struct{}), make(chan struct{})
	r.beforePRPrepare = func() { close(reached); <-proceed }
	row, e := r.StartPRReview(ctx, caller, repo, 9, StartReviewRequest{}, budgets, services)
	must(t, e)
	r.mu.Lock()
	registered := len(r.attempts[row.ID])
	r.mu.Unlock()
	if registered != 1 {
		close(proceed)
		t.Fatal("cancel registration missing before background preparation", registered)
	}
	<-reached
	must(t, r.Cancel(ctx, row.ID))
	close(proceed)
	must(t, r.Close(ctx))
	row, e = r.o.Reviews.GetReview(ctx, row.ID)
	must(t, e)
	if row.Status != ReviewCancelled || len(row.Agents) != 0 || r.o.Manager.LiveCount() != 0 {
		t.Fatal(row)
	}
}
