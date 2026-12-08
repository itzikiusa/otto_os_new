package automation

import (
	"errors"
	"os"
	"otto/internal/chronotime"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoalControllerSourceRetryEvaluationContinuationAndExecutorEnvelopes(t *testing.T) {
	for _, v := range []struct {
		text string
		ok   bool
	}{{`{}`, false}, {`{"summary":"  "}`, false}, {`{"summary":"partial`, false}, {`{"summary":"finished","changed_files":[],"blockers":[]}`, true}, {`before {"summary":"finished"}`, false}, {`{"summary":"done","unknown":1e999}`, true}} {
		if validGoalExecutorResult(v.text) != v.ok {
			t.Fatal(v)
		}
	}
	loop := GoalLoop{CurrentIteration: 1, IterationsStarted: 1, Limits: GoalLoopLimits{MaxIterations: 1}, Ledger: GoalLoopLedger{ResumeEvaluationIteration: pointer(uint32(1))}}
	prior := fallbackGoalEvaluation("executor retried; fresh evaluation required")
	if !goalEvaluationOnly(loop, &prior) {
		t.Fatal("retry at iteration cap must evaluate without another fleet")
	}
	loop.Ledger.ResumeEvaluationIteration = pointer(uint32(2))
	if goalEvaluationOnly(loop, nil) {
		t.Fatal("stale continuation skipped new iteration")
	}
	loop.Ledger.ResumeEvaluationIteration = nil
	if goalEvaluationOnly(loop, nil) {
		t.Fatal("missing continuation skipped new iteration")
	}
}
func TestGoalControllerSourceHumanEvaluationUsesExactRevision(t *testing.T) {
	criterion := AcceptanceCriterion{ID: "human", Text: "inspect", VerifyKind: "human", Verify: "human"}
	loop := GoalLoop{Definition: GoalLoopDefinition{AcceptanceCriteria: []AcceptanceCriterion{criterion, {ID: "machine", VerifyKind: "command"}}}}
	evaluation := GoalLoopEvaluation{Criteria: []EvalCriterion{{ID: "human", Evidence: "Awaiting human verification"}, {ID: "machine", Met: true}}}
	if goalEvaluationOnly(loop, &evaluation) {
		t.Fatal("missing human approval")
	}
	loop.Ledger.Verifications = []GoalHumanVerification{{CriterionID: "human", CriterionRevision: criterion.Revision(), VerifiedBy: "owner", Evidence: "inspected", VerifiedAt: chronotime.Now()}}
	if !goalEvaluationOnly(loop, &evaluation) {
		t.Fatal("valid human evidence should resume evaluation only")
	}
	loop.Definition.AcceptanceCriteria[0].Text = "changed"
	if goalEvaluationOnly(loop, &evaluation) {
		t.Fatal("stale human approval accepted")
	}
}
func TestGoalControllerSourceBlankCommandAndStopParkingOwnership(t *testing.T) {
	for _, v := range []*string{nil, pointer(""), pointer(" \n")} {
		if goalVerifyCommand(v) != nil {
			t.Fatal(v)
		}
	}
	if v := goalVerifyCommand(pointer(" echo ok \n")); v == nil || *v != "echo ok" {
		t.Fatal(v)
	}
	h := NewGoalControl()
	if goalStopLandedWhileRegistered(true, h) {
		t.Fatal("no Stop")
	}
	h.Cancel.Store(true)
	if !goalStopLandedWhileRegistered(true, h) || goalStopLandedWhileRegistered(false, h) {
		t.Fatal("replacement ownership lost")
	}
}
func TestGoalControllerSourceTemporaryPathsAndFinalSymlinkReplacement(t *testing.T) {
	root := t.TempDir()
	if out := goalExecutorOutPath(root, "01HZX", 3, 1); filepath.Dir(out) != root || filepath.Base(out) != "otto-goalloop-01HZX-3-1.json" {
		t.Fatal(out)
	}
	if p := goalPromptPath(root, "../../etc/x", 0, 0); filepath.Dir(p) != root || filepath.Base(p) != "otto-goalloop-invalid-0-0.prompt" {
		t.Fatal(p)
	}
	for _, bad := range []string{"../x", "a/b", "..", "x/../../y"} {
		if got := goalTemporaryFile(root, bad); got != filepath.Join(root, "otto-goalloop-invalid") {
			t.Fatal(bad, got)
		}
	}
	if got := goalTemporaryFile(root, "x\\y"); !strings.HasSuffix(got, "/x\\y") {
		t.Fatal("Unix generic helper must retain literal backslash", got)
	}
	target := filepath.Join(root, "owned.txt")
	link := filepath.Join(root, "planted.prompt")
	must(t, os.WriteFile(target, []byte("keep"), 0600))
	must(t, os.Symlink(target, link))
	must(t, writeGoalOwnedFile(link, []byte("new")))
	b, e := os.ReadFile(target)
	must(t, e)
	if string(b) != "keep" {
		t.Fatal("symlink target truncated", string(b))
	}
	info, e := os.Lstat(link)
	must(t, e)
	if !info.Mode().IsRegular() {
		t.Fatal(info.Mode())
	}
	b, e = os.ReadFile(link)
	must(t, e)
	if string(b) != "new" {
		t.Fatal(string(b))
	}
	e = writeGoalOwnedFile(root, []byte("wrong"))
	if !errors.Is(e, os.ErrExist) || e.Error() != "path is not a regular file" {
		t.Fatal(e)
	}
}
