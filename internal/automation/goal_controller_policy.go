package automation

import (
	"fmt"
	"os"
	"otto/internal/transcript"
	"strings"
)

func validGoalExecutorResult(text string) bool {
	var result ExecutorResult
	return decodeTyped([]byte(text), goalExecutorResultSchema(), &result) == nil && strings.TrimSpace(result.Summary) != ""
}
func goalEvaluationOnly(loop GoalLoop, prior *GoalLoopEvaluation) bool {
	if loop.CurrentIteration > 0 && loop.Ledger.ResumeEvaluationIteration != nil && *loop.Ledger.ResumeEvaluationIteration == loop.CurrentIteration {
		return true
	}
	if prior == nil {
		return false
	}
	awaiting := false
	for _, criterion := range prior.Criteria {
		if criterion.Evidence == "Awaiting human verification" {
			awaiting = true
			break
		}
	}
	if !awaiting {
		return false
	}
	for _, criterion := range loop.Definition.AcceptanceCriteria {
		if criterion.VerifyKind == "human" {
			if loop.Ledger.Verification(criterion) == nil {
				return false
			}
			continue
		}
		met := false
		for _, old := range prior.Criteria {
			if old.ID == criterion.ID && old.Met {
				met = true
				break
			}
		}
		if !met {
			return false
		}
	}
	return true
}
func fallbackGoalEvaluation(reason string) GoalLoopEvaluation {
	return GoalLoopEvaluation{Verdict: "continue", Criteria: []EvalCriterion{}, Feedback: reason, Rationale: reason}
}
func setGoalCriterion(evaluation *GoalLoopEvaluation, id string, met bool, evidence string) {
	for i := range evaluation.Criteria {
		if evaluation.Criteria[i].ID == id {
			evaluation.Criteria[i].Met = met
			evaluation.Criteria[i].Evidence = evidence
			return
		}
	}
	evaluation.Criteria = append(evaluation.Criteria, EvalCriterion{ID: id, Met: met, Evidence: evidence})
}
func goalVerifyCommand(command *string) *string {
	if command == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*command)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
func goalStopLandedWhileRegistered(wasCurrent bool, h *GoalControl) bool {
	return wasCurrent && h.Cancel.Load()
}
func goalTemporaryFile(tempDir, name string) string {
	if strings.Contains(name, "..") {
		return transcript.JoinPath(tempDir, "otto-goalloop-invalid")
	}
	for i := 0; i < len(name); i++ {
		if os.IsPathSeparator(name[i]) {
			return transcript.JoinPath(tempDir, "otto-goalloop-invalid")
		}
	}
	return transcript.JoinPath(tempDir, name)
}
func goalExecutorOutPath(tempDir, id string, iteration uint32, executor uint) string {
	return goalTemporaryFile(tempDir, fmt.Sprintf("otto-goalloop-%s-%d-%d.json", component(id), iteration, executor))
}
func goalPromptPath(tempDir, id string, iteration uint32, executor uint) string {
	return goalTemporaryFile(tempDir, fmt.Sprintf("otto-goalloop-%s-%d-%d.prompt", component(id), iteration, executor))
}

type goalNonRegularFile struct{}

func (goalNonRegularFile) Error() string { return "path is not a regular file" }
func (goalNonRegularFile) Unwrap() error { return os.ErrExist }

// The source owned-file protocol protects the final component, preserving an
// existing regular file's permissions. It does not confine parent components.
func writeGoalOwnedFile(path string, bytes []byte) error {
	if info, e := os.Lstat(path); e == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			if e = os.Remove(path); e != nil {
				return e
			}
		} else if !info.Mode().IsRegular() {
			return goalNonRegularFile{}
		}
	}
	return writeGoalOwnedPlatform(path, bytes)
}
