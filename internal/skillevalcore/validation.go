package skillevalcore

import (
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/skillmodel"
	"strings"
)

type AgentOutcome struct {
	SessionID *string
	Text      string
	Errored   bool
}

func lower(s string) string { return cases.Lower(language.Und).String(s) }
func IsFail(severity string) bool {
	switch lower(severity) {
	case "fail", "error", "critical":
		return true
	}
	return false
}
func SeverityRank(severity string) uint8 {
	switch lower(severity) {
	case "fail", "error", "critical":
		return 3
	case "warn", "warning", "major":
		return 2
	default:
		return 1
	}
}
func FindingKey(f skillmodel.EvalFinding) string {
	return take(strings.Join(strings.Fields(lower(f.Issue)), " "), 80)
}
func MergeFindings(acc *[]skillmodel.EvalFinding, incoming []skillmodel.EvalFinding) {
	for _, f := range incoming {
		key := FindingKey(f)
		found := false
		for i := range *acc {
			e := &(*acc)[i]
			if FindingKey(*e) != key {
				continue
			}
			found = true
			if SeverityRank(f.Severity) > SeverityRank(e.Severity) {
				e.Severity = f.Severity
			}
			if strings.TrimSpace(e.Suggestion) == "" && strings.TrimSpace(f.Suggestion) != "" {
				e.Suggestion = f.Suggestion
			}
			break
		}
		if !found {
			*acc = append(*acc, f)
		}
	}
}
func ScoreFindings(findings []skillmodel.EvalFinding) (bool, float64) {
	pass, score := true, 100.0
	for _, f := range findings {
		switch SeverityRank(f.Severity) {
		case 3:
			score -= 25
			pass = false
		case 2:
			score -= 8
		default:
			score -= 2
		}
	}
	if score < 0 {
		score = 0
	}
	return pass, score
}
func RecordValidationPass(outcome AgentOutcome, scores *[]float64, union *[]skillmodel.EvalFinding) bool {
	if outcome.Errored {
		return false
	}
	findings, ok := ParseFindings(outcome.Text)
	if !ok {
		return false
	}
	_, score := ScoreFindings(findings)
	*scores = append(*scores, score)
	MergeFindings(union, findings)
	return true
}
func FinishValidation(state skillmodel.EvalValidationState, sessionID *string, scores []float64, findings []skillmodel.EvalFinding, passes uint32) skillmodel.EvalValidationState {
	state.SessionID = sessionID
	state.Findings = findings
	if uint64(len(scores)) != uint64(passes) {
		state.Status = "error"
		state.Note = fmt.Sprintf("validation produced %d of %d required findings verdicts", len(scores), passes)
		state.Passed = false
		state.Score = 0
		return state
	}
	state.Status = "done"
	sum := 0.0
	for _, s := range scores {
		sum += s
	}
	state.Score = sum / float64(len(scores))
	state.Passed = true
	for _, f := range findings {
		if IsFail(f.Severity) {
			state.Passed = false
		}
	}
	label, plural, passNote := "passed", "s", ""
	if !state.Passed {
		label = "failed"
	}
	if len(findings) == 1 {
		plural = ""
	}
	if passes > 1 {
		passNote = fmt.Sprintf(" · %d passes", len(scores))
	}
	state.Note = fmt.Sprintf("%s · %d issue%s%s", label, len(findings), plural, passNote)
	return state
}
