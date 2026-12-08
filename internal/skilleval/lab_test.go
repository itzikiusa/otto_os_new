package skilleval

import (
	"context"
	"fmt"
	"otto/internal/skillmodel"
	"testing"
)

func matrixRequest(n int) skillmodel.StartMatrixReq {
	q := skillmodel.StartMatrixReq{Name: "fixture", Mode: "score_only", Skills: []skillmodel.SkillSourceReq{{Kind: "library", Reference: "skill"}}, Prompts: []skillmodel.MatrixPrompt{{Label: "task", Task: "fixture"}}}
	for i := 0; i < n; i++ {
		q.Providers = append(q.Providers, fmt.Sprintf("p%d", i))
	}
	return q
}
func TestSourceMatrixShapeBoundsAndUniqueLabels(t *testing.T) {
	if n, e := validateMatrixShape(matrixRequest(64)); e != nil || n != 64 {
		t.Fatal(n, e)
	}
	for _, n := range []int{65, 0} {
		if _, e := validateMatrixShape(matrixRequest(n)); e == nil {
			t.Fatal(n)
		}
	}
	q := matrixRequest(2)
	q.Providers[1] = q.Providers[0]
	if _, e := validateMatrixShape(q); e == nil {
		t.Fatal("duplicateprovider")
	}
	q = matrixRequest(1)
	q.Prompts = append(q.Prompts, q.Prompts[0])
	if _, e := validateMatrixShape(q); e == nil {
		t.Fatal("duplicateprompt")
	}
}
func TestSourceMatrixCancelDoesNotHideCellReadOrCancellationFailure(t *testing.T) {
	r, u, ws := evalRuntimeFixture(t)
	ctx := context.Background()
	m, e := r.o.Matrices.Create(ctx, ws.ID, "fixture", "generate", "repo", []string{}, []string{}, []skillmodel.MatrixPrompt{}, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	v, e := r.o.Evals.CreateEvalEx(ctx, ws.ID, "skill", "task", "fixture", 1, nil, "generate", nil, &m.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	lease, ok := r.registry.Claim(v.ID + ":retry:validation")
	if !ok {
		t.Fatal("lease")
	}
	defer lease.Release()
	if _, e = r.o.Store.Writer.ExecContext(ctx, `UPDATE skill_evals SET created_at='invalid timestamp' WHERE id=?`, v.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = r.CancelMatrix(ctx, u, m.ID); e == nil {
		t.Fatal("bad row hidden")
	}
	check := func(want string, cancel bool) {
		t.Helper()
		got, e := r.o.Matrices.Get(ctx, m.ID)
		if e != nil || got.Status != want || lease.Flag().Load() != cancel {
			t.Fatal(got, e, lease.Flag().Load())
		}
	}
	check("running", false)
	if _, e = r.o.Store.Writer.ExecContext(ctx, `UPDATE skill_evals SET created_at='2026-10-08T00:00:00Z' WHERE id=?`, v.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = r.o.Store.Writer.ExecContext(ctx, `CREATE TRIGGER reject_matrix_cancel BEFORE UPDATE OF status ON skill_evals WHEN NEW.status='cancelled' BEGIN SELECT RAISE(ABORT,'cancel unavailable');END`); e != nil {
		t.Fatal(e)
	}
	if _, e = r.CancelMatrix(ctx, u, m.ID); e == nil {
		t.Fatal("cancel persistence failure hidden")
	}
	check("running", false)
	if _, e = r.o.Store.Writer.ExecContext(ctx, `DROP TRIGGER reject_matrix_cancel`); e != nil {
		t.Fatal(e)
	}
	if _, e = r.CancelMatrix(ctx, u, m.ID); e != nil {
		t.Fatal(e)
	}
	check("cancelled", true)
}
func TestRuntimeMatrixValidatesEveryCellBeforeCreatingRows(t *testing.T) {
	r, u, ws := evalRuntimeFixture(t)
	other, e := r.o.Workspaces.Create(context.Background(), "foreign", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	g, e := r.o.Golden.Create(context.Background(), other.ID, "foreign", skillmodel.GoldenTaskInput{Name: "foreign", Prompt: "task", Tags: []string{}}, "manual", nil, nil, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	q := matrixRequest(1)
	q.Prompts = append(q.Prompts, skillmodel.MatrixPrompt{Label: "foreign", Task: "foreign", GoldenTaskID: &g.ID})
	if _, e = r.StartMatrix(context.Background(), u, ws.ID, q); e == nil {
		t.Fatal("foreign golden accepted")
	}
	for _, table := range []string{"eval_matrices", "skill_evals", "sessions"} {
		var n int
		if e = r.o.Store.Reader.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM "+table).Scan(&n); e != nil || n != 0 {
			t.Fatal(table, n, e)
		}
	}
}
func TestRuntimeMatrixLaunchesActualOwnedInvalidTargetCellsAndLazyViewSettles(t *testing.T) {
	r, u, ws := evalRuntimeFixture(t)
	ctx := context.Background()
	q := matrixRequest(2)
	q.Target = &skillmodel.EvalTarget{Kind: "path"}
	m, e := r.StartMatrix(ctx, u, ws.ID, q)
	if e != nil || m.Status != "running" {
		t.Fatal(m, e)
	}
	rows, e := r.o.Evals.ListForMatrix(ctx, m.ID)
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	for _, v := range rows {
		if v.DimProvider == nil || v.DimSkill == nil || *v.DimSkill != "skill" || v.DimPrompt == nil || *v.DimPrompt != "task" {
			t.Fatal(v)
		}
		if e = r.Wait(ctx, v.ID); e != nil {
			t.Fatal(e)
		}
	}
	view := MatrixView(ctx, r.o.Evals, r.o.Matrices, m)
	if view.Status != "error" || len(view.Cells) != 2 {
		t.Fatal(view)
	}
	var sessions int
	if e = r.o.Store.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&sessions); e != nil || sessions != 0 {
		t.Fatal(sessions, e)
	}
}
func TestRuntimeGoldenUsesSourceScoreOnlyDefaultAndActualOwnedLaunch(t *testing.T) {
	r, u, ws := evalRuntimeFixture(t)
	ctx := context.Background()
	g, e := r.o.Golden.Create(ctx, ws.ID, "repo", skillmodel.GoldenTaskInput{Name: "golden", Prompt: "task", Skill: "skill", TestCmd: "test", LintCmd: "lint", Tags: []string{}}, "manual", nil, nil, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	v, e := r.RunGolden(ctx, u, g.ID, skillmodel.RunGoldenReq{Target: &skillmodel.EvalTarget{Kind: "path"}})
	if e != nil || v.Mode != "score_only" || v.GoldenTaskID == nil || *v.GoldenTaskID != g.ID {
		t.Fatal(v, e)
	}
	cfg, e := skillmodel.FromValue[skillmodel.StartSkillEvalReq](v.Config)
	if e != nil || cfg.Iterations != 1 || cfg.ValidatorPasses != 1 || cfg.TestCmd == nil || *cfg.TestCmd != "test" || cfg.LintCmd == nil || *cfg.LintCmd != "lint" {
		t.Fatal(cfg, e)
	}
	if e = r.Wait(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
}
