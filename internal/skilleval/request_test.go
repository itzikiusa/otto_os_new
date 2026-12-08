package skilleval

import (
	"context"
	"otto/internal/contextengine"
	"otto/internal/identity"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceValidateEvalRequestChecksGoldenWorkspaceAndNormalizesBeforePersistence(t *testing.T) {
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	u, e := identity.New(store).Create(ctx, "root", "unused-private-hash", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	w := workspaces.New(store)
	ws, e := w.Create(ctx, "Owned", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	other, e := w.Create(ctx, "Foreign", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	goldens := skillrepo.NewGoldenTasks(store)
	g, e := goldens.Create(ctx, other.ID, "repo", skillmodel.GoldenTaskInput{Name: "golden", Prompt: "golden prompt", Skill: "golden-skill", Tags: []string{}}, "manual", nil, nil, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	sources := SourceResolver{Library: contextengine.NewLibrary(t.TempDir()), Home: t.TempDir(), TempDir: t.TempDir()}
	q := skillmodel.StartSkillEvalReq{Mode: " score_only ", GoldenTaskID: &g.ID}
	if _, _, e = validateRequest(ctx, sources, goldens, ws.ID, &q); e == nil || !strings.Contains(e.Error(), "golden task belongs to another workspace") {
		t.Fatal(e)
	}
	q.GoldenTaskID = nil
	q.Source.Reference = "fallback"
	q.Task = "  existing code  "
	name, task, e := validateRequest(ctx, sources, goldens, ws.ID, &q)
	if e != nil || name != "fallback" || task != "existing code" || q.Iterations != 1 || q.Mode != "score_only" {
		t.Fatal(name, task, q, e)
	}
	q = skillmodel.StartSkillEvalReq{Mode: "generate"}
	if _, _, e = validateRequest(ctx, sources, goldens, ws.ID, &q); e == nil || !strings.Contains(e.Error(), "impl_cli is required for generate mode") {
		t.Fatal(e)
	}
	q.ImplCLI = "private"
	if _, _, e = validateRequest(ctx, sources, goldens, ws.ID, &q); e == nil || !strings.Contains(e.Error(), "task is required") {
		t.Fatal(e)
	}
	q.Mode = "unknown"
	if _, _, e = validateRequest(ctx, sources, goldens, ws.ID, &q); e == nil || !strings.Contains(e.Error(), "mode must be generate or score_only") {
		t.Fatal(e)
	}
	var n int
	if e = store.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM skill_evals`).Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
}
