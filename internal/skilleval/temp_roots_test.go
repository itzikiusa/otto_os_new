package skilleval

import (
	"context"
	"otto/internal/sourcetemp"
	"otto/internal/transcript"
	"strings"
	"testing"
)

func TestSourceRuntimeSeparatesCapturedStandardAndUTF8TempRoots(t *testing.T) {
	r, _, _ := evalRuntimeFixture(t)
	roots := sourcetemp.Roots{Standard: "relative/../std//", UTF8: " /raw-output/../ "}
	opts := r.o
	opts.TempDir = "legacy-only"
	opts.TempRoots = &roots
	fresh, e := NewRuntime(context.Background(), opts)
	if e != nil {
		t.Fatal(e)
	}
	defer fresh.Close(context.Background())
	roots.Standard = "changed"
	roots.UTF8 = "changed"
	if fresh.sources().TempDir != "relative/../std//" || fresh.worktrees().TempDir != "relative/../std//" {
		t.Fatal(fresh.sources(), fresh.worktrees())
	}
	if got := fresh.managedPath("eval", "iter1"); got != "relative/../std//otto-skilleval/eval/iter1" {
		t.Fatal(got)
	}
	if got := fresh.outputPath("eval", 1, "impl"); !strings.HasPrefix(got, transcript.JoinPath(" /raw-output/../ ", "otto-skilleval-eval-1-impl-")) {
		t.Fatal(got)
	}
}
func TestSourceRuntimeAcceptsExplicitEmptyAndInvalidUTF8TempRoots(t *testing.T) {
	r, _, _ := evalRuntimeFixture(t)
	for _, raw := range []string{"", string([]byte{0xff})} {
		roots := sourcetemp.FromCapturedTMPDIR(&raw, "unused")
		opts := r.o
		opts.TempDir = ""
		opts.TempRoots = &roots
		fresh, e := NewRuntime(context.Background(), opts)
		if e != nil {
			t.Fatal("source-valid raw captured temp refused", roots, e)
		}
		if got := fresh.managedPath("eval", "iter1"); got != transcript.JoinPath(raw, "otto-skilleval", "eval", "iter1") {
			t.Fatal(got)
		}
		if got := fresh.outputPath("eval", 1, "impl"); !strings.HasPrefix(got, transcript.JoinPath(roots.UTF8, "otto-skilleval-eval-1-impl-")) {
			t.Fatal(got)
		}
		fresh.Close(context.Background())
	}
}
func TestSourceScratchEnvInvalidUTF8FallsBackInsteadOfBecomingOSOverride(t *testing.T) {
	home := "raw/home"
	w := Worktrees{Home: home, ScratchDir: string([]byte{0xff})}
	got, e := w.ScratchPath()
	if e != nil || got != "raw/home/Otto/SkillsEvaluator" {
		t.Fatal(got, e)
	}
}
