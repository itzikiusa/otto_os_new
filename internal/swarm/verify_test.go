package swarm

import (
	"context"
	"otto/internal/swarmrepo"
	"testing"
)

type verifyScript struct {
	verdicts       []*Verdict
	fix            FixOutcome
	budget, cancel bool
	cancelAt       string
	trace          []string
	scrutiny       []uint32
	iterations     []int64
	merge          string
}

func (s *verifyScript) step(v string) {
	s.trace = append(s.trace, v)
	if s.cancelAt == v {
		s.cancel = true
	}
}
func (s *verifyScript) VerifyGoal(_ context.Context, g swarmrepo.SwarmGoal, n uint32) *Verdict {
	s.scrutiny = append(s.scrutiny, n)
	s.step("verify")
	if len(s.verdicts) == 0 {
		return nil
	}
	v := s.verdicts[0]
	s.verdicts = s.verdicts[1:]
	return v
}
func (s *verifyScript) RequestFix(context.Context, swarmrepo.SwarmGoal, Verdict) FixOutcome {
	s.step("fix")
	return s.fix
}
func (s *verifyScript) MergeBack(context.Context) string { s.step("merge"); return s.merge }
func (s *verifyScript) Record(_ context.Context, _ swarmrepo.SwarmGoal, status string, n int64, _ *Verdict) {
	s.step("record:" + status)
	s.iterations = append(s.iterations, n)
}
func (s *verifyScript) RecordIterations(_ context.Context, _ swarmrepo.SwarmGoal, n int64) {
	s.step("iterations")
	s.iterations = append(s.iterations, n)
}
func (s *verifyScript) PostVerdict(context.Context, swarmrepo.SwarmGoal, Verdict) { s.step("post") }
func (s *verifyScript) Escalate(_ context.Context, _ swarmrepo.SwarmGoal, why string) {
	s.step("escalate:" + why)
}
func (s *verifyScript) Cancelled() bool                 { return s.cancel }
func (s *verifyScript) OverBudget(context.Context) bool { s.step("budget"); return s.budget }
func TestVerifierParseFailClosedAndDecisionTable(t *testing.T) {
	v := ParseVerdict("{} prose {\"target_met\":\"true\",\"blocker\":1}")
	if v == nil || v.TargetMet || !v.Blocker || v.Findings == nil {
		t.Fatal(v)
	}
	wrong := ParseVerdict(`{"target_met":false,"measured":123,"blocker":null}`)
	if wrong == nil || wrong.Measured != nil || !wrong.Blocker {
		t.Fatal("non-string measured must remain None", wrong)
	}
	if ParseVerdict(`{"other":true}`) != nil {
		t.Fatal("accepted unrelated object")
	}
	if v = ParseVerdict("```json\n{\"target_met\":true}\n```"); v == nil || !v.TargetMet {
		t.Fatal(v)
	}
	g := swarmrepo.SwarmGoal{Blocking: true, MaxRetries: 2}
	if Classify(g, Verdict{TargetMet: true, Blocker: true}, 0) != Pass || Classify(g, Verdict{Blocker: true}, 0) != RequestFix || Classify(g, Verdict{Blocker: true}, 2) != Unmet || Classify(g, Verdict{}, 2) != Warned {
		t.Fatal("decision table")
	}
	g.Blocking = false
	if Classify(g, Verdict{Blocker: true}, 0) != Warned {
		t.Fatal("advisory fixes")
	}
}
func TestVerificationSequentialRecoveryAndMergeFences(t *testing.T) {
	ctx := context.Background()
	goal := swarmrepo.SwarmGoal{ID: "g", Blocking: true, MaxRetries: 2, Iterations: 1}
	pass := &Verdict{TargetMet: true}
	miss := &Verdict{Blocker: true}
	for _, tc := range []struct {
		name               string
		script             verifyScript
		blocked, cancelled bool
		status             string
		wantFix            bool
	}{{"resume-fix", verifyScript{verdicts: []*Verdict{miss, pass}, fix: FixCompleted, merge: "merged"}, false, false, "passed", true}, {"failed-fix", verifyScript{verdicts: []*Verdict{miss}, fix: FixFailed}, true, false, "unmet", true}, {"budget", verifyScript{verdicts: []*Verdict{miss}, budget: true}, true, false, "unmet", false}, {"no-verdict", verifyScript{}, true, false, "error", false}, {"cancel-verdict", verifyScript{verdicts: []*Verdict{pass}, cancelAt: "verify"}, false, true, "", false}, {"cancel-fix", verifyScript{verdicts: []*Verdict{miss}, cancelAt: "fix"}, false, true, "", true}, {"cancel-final-record", verifyScript{verdicts: []*Verdict{pass}, cancelAt: "record:passed"}, false, true, "passed", false}, {"merge-conflict", verifyScript{verdicts: []*Verdict{pass}, merge: "conflicts"}, true, false, "passed", false}, {"up-to-date", verifyScript{verdicts: []*Verdict{pass}, merge: "up_to_date"}, false, false, "passed", false}} {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.script
			out := RunVerification(ctx, []swarmrepo.SwarmGoal{goal}, &s)
			if out.Blocked != tc.blocked || out.Cancelled != tc.cancelled {
				t.Fatal(out, s.trace)
			}
			if tc.status != "" && (len(out.Results) != 1 || out.Results[0].Status != tc.status) {
				t.Fatal(out)
			}
			fix, merge := false, false
			for _, v := range s.trace {
				fix = fix || v == "fix"
				merge = merge || v == "merge"
			}
			if fix != tc.wantFix || merge && (out.Cancelled || tc.name != "merge-conflict" && out.Blocked) {
				t.Fatal(out, s.trace)
			}
			if len(s.scrutiny) > 0 && s.scrutiny[0] != 2 {
				t.Fatal("resume scrutiny", s.scrutiny)
			}
			if tc.name == "resume-fix" && (len(s.iterations) != 2 || s.iterations[0] != 2 || s.scrutiny[1] != 3) {
				t.Fatal(s)
			}
		})
	}
	s := verifyScript{verdicts: []*Verdict{miss}, merge: "merged"}
	terminal := goal
	terminal.Status = "unmet"
	out := RunVerification(ctx, []swarmrepo.SwarmGoal{terminal, goal}, &s)
	if !out.Blocked || len(out.Results) != 2 {
		t.Fatal(out)
	}
	for _, v := range s.trace {
		if v == "fix" || v == "budget" || v == "merge" {
			t.Fatal("spent after blocked", s.trace)
		}
	}
}
