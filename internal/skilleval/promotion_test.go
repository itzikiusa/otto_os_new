package skilleval

import (
	"context"
	"os"
	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/proof"
	"otto/internal/skillmodel"
	"strings"
	"testing"
)

func TestSourcePromotionBacksUpExistingLibrarySkillFirst(t *testing.T) {
	lib := contextengine.NewLibrary(t.TempDir())
	path, e := backupLibrarySkill(lib, "fresh")
	if e != nil || path != nil {
		t.Fatal(path, e)
	}
	original, _ := lib.SkillPath("kept")
	sourceWrite(t, original, "original body")
	path, e = backupLibrarySkill(lib, "kept")
	if e != nil || path == nil {
		t.Fatal(path, e)
	}
	if !strings.HasPrefix(*path, lib.Root+"/skills-backup/") {
		t.Fatal(*path)
	}
	body, e := os.ReadFile(*path)
	if e != nil || string(body) != "original body" {
		t.Fatal(string(body), e)
	}
}
func TestSourcePromotionIgnoresCachedPassWhenLiveProofMissingOrForeign(t *testing.T) {
	r, u, ws := evalRuntimeFixture(t)
	ctx := context.Background()
	v, e := r.o.Evals.CreateEval(ctx, ws.ID, "skill", "task", "fixture", 1, nil)
	if e != nil {
		t.Fatal(e)
	}
	it, e := r.o.Evals.AddIteration(ctx, v.ID, 1, nil, "skill", "body", "fixture", nil)
	if e != nil {
		t.Fatal(e)
	}
	v.Status = skillmodel.EvalDone
	it.Status = "done"
	it.Scoring = &skillmodel.EvalScore{Composite: 100, ProofStatus: "passed", Weights: skillmodel.DefaultScoreWeights()}
	missing := "missing"
	it.ProofPackID = &missing
	if gate := r.iterationGate(ctx, v, it); gate.Allowed {
		t.Fatal(gate)
	}
	p, e := r.o.Proof.Gate(ctx, proof.WorkItemTask, "different-iteration", ws.ID, "foreign", u.ID)
	if e != nil {
		t.Fatal(e)
	}
	it.ProofPackID = &p.ID
	if gate := r.iterationGate(ctx, v, it); gate.Allowed {
		t.Fatal(gate)
	}
}
func TestSourcePromoteRequiresRootAndHumanBeforeReviewRead(t *testing.T) {
	r, u, _ := evalRuntimeFixture(t)
	a := auth.Context{RealUser: u, EffectiveUser: u}
	_, e := r.Promote(context.Background(), a, "missing", skillmodel.PromoteSkillReq{})
	if e == nil || !strings.Contains(e.Error(), "requires root") {
		t.Fatal(e)
	}
	a.EffectiveUser.IsRoot = true
	sid := "managed"
	a.ManagedSessionID = &sid
	_, e = r.Promote(context.Background(), a, "missing", skillmodel.PromoteSkillReq{})
	if e == nil || !strings.Contains(e.Error(), "a person signed in to Otto must do this") {
		t.Fatal(e)
	}
}
