package skillscore

import (
	"math"
	"otto/internal/skillmodel"
	"strings"
	"testing"
)

func sourceScore(tests, lint skillmodel.SignalScore, diff skillmodel.DiffScore, review skillmodel.SignalScore, human skillmodel.HumanScore) skillmodel.EvalScore {
	s := skillmodel.EvalScore{Tests: tests, Lint: lint, Diff: diff, Review: review, Human: human, Weights: skillmodel.DefaultScoreWeights()}
	s.Composite = ComputeComposite(&s)
	return s
}
func u8(v uint8) *uint8      { return &v }
func f64(v float64) *float64 { return &v }

// Original eleven eval_score.rs groups retain every assertion predicate.
func TestSourceCompositeRenormalizesOverPresentSignals(t *testing.T) {
	s := sourceScore(SignalFromCmd(true, true, "pass"), skillmodel.SignalScore{}, DiffScore(1, 5, 0, 0, 0), skillmodel.SignalScore{}, HumanScore(nil, "", ""))
	if !(math.Abs(s.Composite-100) < 1e-9) {
		t.Fatal(s.Composite)
	}
}
func TestSourceCompositeBlendsPassAndFail(t *testing.T) {
	s := sourceScore(SignalFromCmd(true, true, ""), skillmodel.SignalScore{}, skillmodel.DiffScore{}, SignalScore(true, 40, ""), HumanScore(nil, "", ""))
	want := (100*.35 + 40*.25) / (.35 + .25)
	if !(math.Abs(s.Composite-want) < 1e-9) {
		t.Fatal(s.Composite, want)
	}
}
func TestSourceCompositeZeroWhenNothingRan(t *testing.T) {
	s := sourceScore(skillmodel.SignalScore{}, skillmodel.SignalScore{}, skillmodel.DiffScore{}, skillmodel.SignalScore{}, HumanScore(nil, "", ""))
	if s.Composite != 0 {
		t.Fatal(s.Composite)
	}
}
func TestSourceHumanRatingMapsToPercent(t *testing.T) {
	if HumanScore(u8(5), "", "").Score != 100 {
		t.Fatal("5")
	}
	if HumanScore(u8(0), "", "").Score != 0 {
		t.Fatal("0")
	}
	if !(math.Abs(HumanScore(u8(3), "", "").Score-60) < 1e-9) {
		t.Fatal("3")
	}
}
func TestSourceDiffScorePenalizesRisk(t *testing.T) {
	if DiffScore(1, 10, 0, 0, 0).Score != 100 {
		t.Fatal("0")
	}
	if DiffScore(1, 10, 0, 1, 50).Score != 50 {
		t.Fatal("50")
	}
	if DiffScore(1, 10, 0, 5, 90).Score != 20 {
		t.Fatal("cap")
	}
}
func TestSourceGateBlocksLowScore(t *testing.T) {
	g := PromoteGate(f64(60), "passed", 80, true)
	if g.Allowed || g.ScoreOk || !g.ProofOk {
		t.Fatal(g)
	}
	found := false
	for _, r := range g.Reasons {
		found = found || strings.Contains(r, "below")
	}
	if !found {
		t.Fatal(g)
	}
}
func TestSourceGateBlocksUnpassedProof(t *testing.T) {
	g := PromoteGate(f64(95), "partial", 80, true)
	if g.Allowed || !g.ScoreOk || g.ProofOk {
		t.Fatal(g)
	}
	found := false
	for _, r := range g.Reasons {
		found = found || strings.Contains(r, "proof pack")
	}
	if !found {
		t.Fatal(g)
	}
}
func TestSourceGateAllowsWhenBothPass(t *testing.T) {
	g := PromoteGate(f64(85), "passed", 80, true)
	if !g.Allowed || len(g.Reasons) != 0 {
		t.Fatal(g)
	}
}
func TestSourceGateWaivedProofCountsAsOK(t *testing.T) {
	g := PromoteGate(f64(85), "waived", 80, true)
	if !g.ProofOk || !g.Allowed {
		t.Fatal(g)
	}
}
func TestSourceGateIgnoresProofWhenNotRequired(t *testing.T) {
	if !PromoteGate(f64(85), "partial", 80, false).Allowed {
		t.Fatal("proof not ignored")
	}
}
func TestSourceGateNoneScoreBlocks(t *testing.T) {
	g := PromoteGate(nil, "passed", 80, true)
	if g.Allowed || g.ScoreOk {
		t.Fatal(g)
	}
}
func TestSourceSignalFieldsAndFloatClampEdges(t *testing.T) {
	for _, v := range []struct {
		ran, success bool
		want         float64
	}{{false, false, 0}, {false, true, 0}, {true, false, 0}, {true, true, 100}} {
		got := SignalFromCmd(v.ran, v.success, " detail\n")
		if got.Ran != v.ran || got.Score != v.want || got.Detail != " detail\n" {
			t.Fatal(got)
		}
	}
	for _, v := range []struct{ in, want float64 }{{-1, 0}, {101, 100}, {math.Inf(1), 100}, {math.Inf(-1), 0}, {math.Copysign(0, -1), math.Copysign(0, -1)}, {math.Float64frombits(0xfff8000000000123), math.Float64frombits(0xfff8000000000123)}} {
		s := SignalScore(false, v.in, "raw")
		if s.Ran || s.Detail != "raw" || math.Float64bits(s.Score) != math.Float64bits(v.want) {
			t.Fatalf("%x -> %x want %x", math.Float64bits(v.in), math.Float64bits(s.Score), math.Float64bits(v.want))
		}
	}
	d := DiffScore(0, math.MaxUint32, 7, math.MaxUint32, 255)
	if d.Ran || d.FilesChanged != 0 || d.Additions != math.MaxUint32 || d.Deletions != 7 || d.Risky != math.MaxUint32 || d.Score != 20 || d.Detail != "0 file(s), +4294967295/-7, risk 255" {
		t.Fatal(d)
	}
	rating := uint8(255)
	h := HumanScore(&rating, " note ", " rater ")
	rating = 1
	if h.Rating == nil || *h.Rating != 255 || h.Score != 100 || h.Note != " note " || h.Rater != " rater " {
		t.Fatal(h)
	}
	if h := HumanScore(nil, "n", "r"); h.Rating != nil || h.Score != 0 || h.Note != "n" || h.Rater != "r" {
		t.Fatal(h)
	}
}
func TestSourceCompositeNonpositiveWeightsNaNAndNonFusedArithmetic(t *testing.T) {
	s := skillmodel.EvalScore{Tests: skillmodel.SignalScore{Ran: true, Score: math.NaN()}, Weights: skillmodel.ScoreWeights{Tests: math.NaN()}}
	if ComputeComposite(&s) != 0 {
		t.Fatal("NaN weight must be excluded")
	}
	for _, w := range []float64{-1, math.Inf(-1), 0, math.Copysign(0, -1)} {
		s.Weights.Tests = w
		if ComputeComposite(&s) != 0 {
			t.Fatal(w)
		}
	}
	s.Weights.Tests = 1
	if !math.IsNaN(ComputeComposite(&s)) {
		t.Fatal("ran NaN signal must propagate")
	}
	s.Tests.Score = 1000
	if ComputeComposite(&s) != 100 {
		t.Fatal("composite max")
	}
	s.Tests.Score = -1000
	if ComputeComposite(&s) != 0 {
		t.Fatal("composite min")
	}
	s.Tests.Score = 1
	s.Weights.Tests = math.Inf(1)
	if !math.IsNaN(ComputeComposite(&s)) {
		t.Fatal("inf/inf must remain NaN")
	}
	// Strict source f64 product rounding before accumulation, not Go's permitted
	// fused multiply-add. This exact binary cancellation is zero in Rust.
	s = skillmodel.EvalScore{Tests: skillmodel.SignalScore{Ran: true, Score: -1.0000000000000004}, Lint: skillmodel.SignalScore{Ran: true, Score: 1.0000000000000002}, Weights: skillmodel.ScoreWeights{Tests: 1, Lint: 1.0000000000000002}}
	if got := ComputeComposite(&s); math.Float64bits(got) != 0 {
		t.Fatalf("fused contraction %x", math.Float64bits(got))
	}
}
func TestSourceGateExactReasonsRoundingAndNonfiniteEdges(t *testing.T) {
	g := PromoteGate(nil, "", -1, true)
	if g.Allowed || g.ScoreOk || g.ProofOk || len(g.Reasons) != 2 || g.Reasons[0] != "composite score 0 is below the -1 threshold" || g.Reasons[1] != "proof pack is 'missing' (a code change needs a passing recognized test command to pass proof)" {
		t.Fatal(g)
	}
	g = PromoteGate(f64(80.5), " passed ", 81.5, true)
	if len(g.Reasons) != 2 || g.Reasons[0] != "composite score 80 is below the 82 threshold" || !strings.Contains(g.Reasons[1], "' passed '") {
		t.Fatal(g)
	}
	g = PromoteGate(f64(math.NaN()), "passed", math.Inf(1), true)
	if g.Allowed || !math.IsNaN(g.Score) || len(g.Reasons) != 1 || g.Reasons[0] != "composite score NaN is below the inf threshold" {
		t.Fatal(g)
	}
	g = PromoteGate(f64(math.Inf(-1)), "passed", math.Inf(1), true)
	if g.Reasons[0] != "composite score -inf is below the inf threshold" {
		t.Fatal(g)
	}
	g = PromoteGate(f64(80), "passed", 80, true)
	if !g.Allowed || g.Reasons == nil || g.Score != 80 || g.Threshold != 80 || g.ProofStatus != "passed" || !g.RequireProof {
		t.Fatal(g)
	}
}
