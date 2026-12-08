package skillscore

import (
	"fmt"
	"math"
	"otto/internal/skillmodel"
	"strconv"
)

func SignalFromCmd(ran, success bool, detail string) skillmodel.SignalScore {
	score := 0.0
	if ran && success {
		score = 100
	}
	return skillmodel.SignalScore{Ran: ran, Score: score, Detail: detail}
}

// Rust f64::clamp uses ordered comparisons, preserving NaN and signed zero.
func clampScore(score float64) float64 {
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	return score
}
func SignalScore(ran bool, score float64, detail string) skillmodel.SignalScore {
	return skillmodel.SignalScore{Ran: ran, Score: clampScore(score), Detail: detail}
}
func DiffScore(files, additions, deletions, risky uint32, risk uint8) skillmodel.DiffScore {
	return skillmodel.DiffScore{Ran: files > 0, FilesChanged: files, Additions: additions, Deletions: deletions, Risky: risky, Score: 100 - float64(min(risk, 80)), Detail: fmt.Sprintf("%d file(s), +%d/-%d, risk %d", files, additions, deletions, risk)}
}
func HumanScore(rating *uint8, note, rater string) skillmodel.HumanScore {
	s := skillmodel.HumanScore{Note: note, Rater: rater}
	if rating != nil {
		value := *rating
		s.Rating = &value
		s.Score = float64(min(value, 5)) / 5 * 100
	}
	return s
}
func ComputeComposite(s *skillmodel.EvalScore) float64 {
	num, den := 0.0, 0.0
	add := func(ran bool, weight, score float64) {
		if ran && weight > 0 {
			// Explicit rounding prevents Go's permitted FMA contraction; the source
			// evaluates its f64 multiplication before accumulating the addition.
			num += float64(weight * score)
			den += weight
		}
	}
	add(s.Tests.Ran, s.Weights.Tests, s.Tests.Score)
	add(s.Lint.Ran, s.Weights.Lint, s.Lint.Score)
	add(s.Diff.Ran, s.Weights.Diff, s.Diff.Score)
	add(s.Review.Ran, s.Weights.Review, s.Review.Score)
	add(s.Human.Rating != nil, s.Weights.Human, s.Human.Score)
	if den <= 0 {
		return 0
	}
	return clampScore(num / den)
}
func PromoteGate(bestScore *float64, proofStatus string, minScore float64, requireProof bool) skillmodel.PromoteGate {
	score := 0.0
	if bestScore != nil {
		score = *bestScore
	}
	scoreOK := bestScore != nil && score >= minScore
	proofOK := !requireProof || proofStatus == "passed" || proofStatus == "waived"
	reasons := make([]string, 0, 2)
	if !scoreOK {
		reasons = append(reasons, "composite score "+rounded(score)+" is below the "+rounded(minScore)+" threshold")
	}
	if !proofOK {
		status := proofStatus
		if status == "" {
			status = "missing"
		}
		reasons = append(reasons, "proof pack is '"+status+"' (a code change needs a passing recognized test command to pass proof)")
	}
	return skillmodel.PromoteGate{Allowed: scoreOK && proofOK, Score: score, Threshold: minScore, ProofStatus: proofStatus, RequireProof: requireProof, ScoreOk: scoreOK, ProofOk: proofOK, Reasons: reasons}
}

// Source {:.0} rounds finite values to nearest/even without exponent notation.
// This formats diagnostic text, not JSON; DTO JSON remains skillmodel's owner.
func rounded(value float64) string {
	if math.IsInf(value, 1) {
		return "inf"
	}
	if math.IsInf(value, -1) {
		return "-inf"
	}
	return strconv.FormatFloat(value, 'f', 0, 64)
}
