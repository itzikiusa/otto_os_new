package skilleval

import (
	"context"
	"os"
	"otto/internal/orderedjson"
	"otto/internal/skillmodel"
	"path/filepath"
	"testing"
)

func TestSourceScratchDirectoryUsesCapturedOverrideWithoutCleaningOSComponents(t *testing.T) {
	w := Worktrees{Home: "/private/home", TempDir: t.TempDir()}
	p, e := w.ScratchPath()
	if e != nil || p != "/private/home/Otto/SkillsEvaluator" {
		t.Fatal(p, e)
	}
	w.ScratchDir = "  /private/link/../scratch  "
	p, e = w.ScratchPath()
	if e != nil || p != "/private/link/../scratch" {
		t.Fatal(p, e)
	}
	w.Home = ""
	w.ScratchDir = " \t"
	if _, e = w.ScratchPath(); e == nil {
		t.Fatal("missing home accepted")
	}
}
func TestSourceCleanupPreservesScoreOnlyUserPathsWithSimilarTempPrefix(t *testing.T) {
	root := t.TempDir()
	user := filepath.Join(root, "otto-skilleval-user-repo-private")
	sourceWrite(t, filepath.Join(user, "user-work.txt"), "keep this work")
	target := orderedjson.New()
	target.Set("kind", "path")
	config := orderedjson.New()
	config.Set("target", target)
	v := skillmodel.SkillEval{ID: "eval", Mode: "score_only", Config: config, Iterations: []skillmodel.EvalIteration{{Iter: 1, WorktreePath: &user}}}
	w := Worktrees{Home: t.TempDir(), TempDir: root}
	w.Cleanup(context.Background(), user, v)
	body, e := os.ReadFile(filepath.Join(user, "user-work.txt"))
	if e != nil || string(body) != "keep this work" {
		t.Fatal(string(body), e)
	}
}
