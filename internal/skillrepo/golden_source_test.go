package skillrepo

import (
	"context"
	sm "otto/internal/skillmodel"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"testing"
)

func evalPrivateStore(t *testing.T) *state.Store {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "skills.db"))
	evalMust(t, e)
	t.Cleanup(func() { s.Close() })
	return s
}
func evalMust(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func evalPredicate(t *testing.T, line int, ok bool) {
	t.Helper()
	if !ok {
		t.Fatalf("original Skills DAO assertion line%d failed", line)
	}
}
func evalPtr[T any](v T) *T { return &v }
func evalGoldenInput(name string) sm.GoldenTaskInput {
	return sm.GoldenTaskInput{Name: name, Prompt: "do X", TestCmd: "cargo test", Tags: []string{"go"}, Enabled: true}
}
func TestSourceEvalLab(t *testing.T) {
	ctx := context.Background()
	t.Run("golden_crud_and_repo_filter", func(t *testing.T) {
		r := NewGoldenTasks(evalPrivateStore(t))
		a, e := r.Create(ctx, "ws1", "repoA", evalGoldenInput("task A"), "manual", nil, nil, "root")
		evalMust(t, e)
		_, e = r.Create(ctx, "ws1", "repoB", evalGoldenInput("task B"), "manual", nil, nil, "root")
		evalMust(t, e)
		evalPredicate(t, 372, a.Origin == "manual")
		evalPredicate(t, 373, reflect.DeepEqual(a.Tags, []string{"go"}))
		rows, e := r.List(ctx, "ws1", evalPtr("repoA"))
		evalMust(t, e)
		evalPredicate(t, 376, len(rows) == 1)
		rows, e = r.List(ctx, "ws1", nil)
		evalMust(t, e)
		evalPredicate(t, 377, len(rows) == 2)
		up := evalGoldenInput("task A renamed")
		up.TestCmd = "go test ./..."
		a, e = r.Update(ctx, a.ID, up)
		evalMust(t, e)
		evalPredicate(t, 383, a.Name == "task A renamed")
		evalPredicate(t, 384, a.TestCmd == "go test ./...")
		evalMust(t, r.Delete(ctx, a.ID))
		rows, e = r.List(ctx, "ws1", nil)
		evalMust(t, e)
		evalPredicate(t, 388, len(rows) == 1)
	})
	t.Run("regression_dedupe_by_source_iter", func(t *testing.T) {
		r := NewGoldenTasks(evalPrivateStore(t))
		found, e := r.FindBySourceIter(ctx, "iterX")
		evalMust(t, e)
		evalPredicate(t, 395, found == nil)
		g, e := r.Create(ctx, "ws1", "repoA", evalGoldenInput("reg"), "regression", evalPtr("ev1"), evalPtr("iterX"), "root")
		evalMust(t, e)
		evalPredicate(t, 408, g.Origin == "regression")
		found, e = r.FindBySourceIter(ctx, "iterX")
		evalMust(t, e)
		evalPredicate(t, 410, found != nil && found.ID == g.ID)
		_, e = r.Create(ctx, "ws1", "repoA", evalGoldenInput("reg2"), "regression", evalPtr("ev1"), evalPtr("iterX"), "root")
		evalPredicate(t, 423, e != nil)
	})
	t.Run("matrix_create_get_list", func(t *testing.T) {
		r := NewMatrices(evalPrivateStore(t))
		prompts := []sm.MatrixPrompt{{Label: "P1", Task: "do X"}}
		m, e := r.Create(ctx, "ws1", "claude-vs-codex", "score_only", "repoA", []string{"claude", "codex"}, []string{"golang-feature"}, prompts, "root")
		evalMust(t, e)
		evalPredicate(t, 448, m.Status == "running")
		evalPredicate(t, 449, len(m.Providers) == 2)
		evalPredicate(t, 450, len(m.Prompts) == 1)
		evalMust(t, r.SetStatus(ctx, m.ID, "done"))
		m, e = r.Get(ctx, m.ID)
		evalMust(t, e)
		evalPredicate(t, 453, m.Status == "done")
		rows, e := r.List(ctx, "ws1")
		evalMust(t, e)
		evalPredicate(t, 454, len(rows) == 1)
	})
}
