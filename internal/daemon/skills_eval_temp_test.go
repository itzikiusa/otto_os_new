package daemon

import (
	"context"
	"otto/internal/sourcetemp"
	"path/filepath"
	"testing"
)

// Captures here are pure values. Native absent-TMPDIR capture is root's separate
// actual Darwin gate; the helper must not query the OS or select ambient roots.
func TestSkillsEvalHostCapturedTempRootsEmptyDistinctAndLegacy(t *testing.T) {
	f := newSkillsEvalFixture(t)
	ctx := context.Background()
	for _, roots := range []sourcetemp.Roots{{Standard: "", UTF8: ""}, {Standard: filepath.Join(t.TempDir(), "raw-standard") + "/alias/..", UTF8: filepath.Join(t.TempDir(), "raw-result") + "/alias/.."}} {
		o := f.options
		o.TempDir = ""
		o.TempRoots = &roots
		copied := copySkillsEvalOptions(o)
		if copied.TempRoots == nil || copied.TempRoots == o.TempRoots || *copied.TempRoots != roots {
			t.Fatal("temp snapshot not copied exactly", copied.TempRoots)
		}
		want := roots
		roots.Standard = "caller-mutated-standard"
		roots.UTF8 = "caller-mutated-result"
		if *copied.TempRoots != want {
			t.Fatal("caller mutated retained temp roots", *copied.TempRoots, want)
		}
		owner, e := composeSkillsEval(ctx, f.review.base.store, f.review.manager, f.review.providers, f.review.base.bus, copied)
		if e != nil {
			t.Fatal("explicit captured temp roots must permit empty legacy TempDir", e)
		}
		if e = owner.Close(ctx); e != nil {
			t.Fatal(e)
		}
	}
	legacy := f.options
	if legacy.TempRoots != nil || copySkillsEvalOptions(legacy).TempRoots != nil {
		t.Fatal("legacy nil roots invented")
	}
	owner, e := composeSkillsEval(ctx, f.review.base.store, f.review.manager, f.review.providers, f.review.base.bus, legacy)
	if e != nil {
		t.Fatal("legacy explicit TempDir rejected", e)
	}
	if e = owner.Close(ctx); e != nil {
		t.Fatal(e)
	}
	legacy.TempDir = ""
	if owner, e = composeSkillsEval(ctx, f.review.base.store, f.review.manager, f.review.providers, f.review.base.bus, legacy); e == nil || owner != nil {
		if owner != nil {
			owner.Close(ctx)
		}
		t.Fatal("missing both explicit roots and legacy temp accepted")
	}
}
