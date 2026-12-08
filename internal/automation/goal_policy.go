package automation

import (
	"otto/internal/chronotime"
	"otto/internal/serdejson"
	"sort"
	"strings"
)

func (s *GoalLoopStatus) UnmarshalJSON(raw []byte) error {
	v, e := serdejson.ParseEnum(raw, []string{"draft", "running", "paused", "blocked", "succeeded", "exhausted", "failed", "stopped"})
	if e != nil {
		return e
	}
	*s = GoalLoopStatus(v)
	return nil
}
func (s *GoalLoopPhase) UnmarshalJSON(raw []byte) error {
	v, e := serdejson.ParseEnum(raw, []string{"planning", "executing", "evaluating", "digesting", "waiting", "done"})
	if e != nil {
		return e
	}
	*s = GoalLoopPhase(v)
	return nil
}

type GoalLoopStatus string

const (
	GoalDraft     GoalLoopStatus = "draft"
	GoalRunning   GoalLoopStatus = "running"
	GoalPaused    GoalLoopStatus = "paused"
	GoalBlocked   GoalLoopStatus = "blocked"
	GoalSucceeded GoalLoopStatus = "succeeded"
	GoalExhausted GoalLoopStatus = "exhausted"
	GoalFailed    GoalLoopStatus = "failed"
	GoalStopped   GoalLoopStatus = "stopped"
)

func ParseGoalLoopStatus(s string) (GoalLoopStatus, bool) {
	switch GoalLoopStatus(s) {
	case GoalDraft, GoalRunning, GoalPaused, GoalBlocked, GoalSucceeded, GoalExhausted, GoalFailed, GoalStopped:
		return GoalLoopStatus(s), true
	}
	return "", false
}
func (s GoalLoopStatus) IsTerminal() bool {
	return s == GoalSucceeded || s == GoalExhausted || s == GoalFailed || s == GoalStopped
}

type GoalLoopPhase string

const (
	PhasePlanning   GoalLoopPhase = "planning"
	PhaseExecuting  GoalLoopPhase = "executing"
	PhaseEvaluating GoalLoopPhase = "evaluating"
	PhaseDigesting  GoalLoopPhase = "digesting"
	PhaseWaiting    GoalLoopPhase = "waiting"
	PhaseDone       GoalLoopPhase = "done"
)

func parsePhase(s string) GoalLoopPhase {
	switch GoalLoopPhase(s) {
	case PhasePlanning, PhaseExecuting, PhaseEvaluating, PhaseDigesting, PhaseWaiting:
		return GoalLoopPhase(s)
	}
	return PhaseDone
}
func DefaultGoalLoopLimits() GoalLoopLimits {
	return GoalLoopLimits{MaxIterations: 5, MaxRuntimeSecs: 1800, PerPhaseTimeoutSecs: 600, MaxAttemptsPerExecutor: 3}
}
func DefaultGoalLoopConfig() GoalLoopConfig {
	return GoalLoopConfig{Mode: "build", SourceLinks: []string{}, Skills: []string{}, Executors: []GoalLoopAgentCfg{{Name: "Executor", Provider: "claude"}}, Planner: GoalLoopRoleCfg{Provider: "claude", Model: "sonnet", Prompt: DefaultPlannerPrompt}, Evaluator: GoalLoopRoleCfg{Provider: "claude", Model: "sonnet", Prompt: DefaultEvaluatorPrompt}, Digester: GoalLoopRoleCfg{Provider: "claude", Model: "haiku", Prompt: DefaultDigesterPrompt}, Definer: GoalLoopRoleCfg{Provider: "claude", Model: "sonnet", Prompt: DefaultDefinerPrompt}}
}
func (c AcceptanceCriterion) Revision() string {
	raw, e := sourceJSON(c)
	if e != nil {
		return ""
	}
	return string(raw)
}
func (l GoalLoopLedger) Verification(c AcceptanceCriterion) *GoalHumanVerification {
	revision := c.Revision()
	for i := range l.Verifications {
		v := &l.Verifications[i]
		if v.CriterionID == c.ID && v.CriterionRevision == revision && strings.TrimSpace(v.Evidence) != "" {
			return v
		}
	}
	return nil
}
func (l GoalLoop) ElapsedSecsAt(now chronotime.Time) uint64 {
	open := uint64(0)
	if l.RunStartedAt != nil {
		secs := now.Sub(*l.RunStartedAt).NumSeconds()
		if secs > 0 {
			open = uint64(secs)
		}
	}
	return l.ElapsedSecs + open
}
func InterruptedWindowSecs(start, lastAlive, now chronotime.Time) uint64 {
	until := lastAlive
	if now.Compare(until) < 0 {
		until = now
	}
	if until.Compare(start) < 0 {
		until = start
	}
	secs := until.Sub(start).NumSeconds()
	if secs < 0 {
		return 0
	}
	return uint64(secs)
}
func ReconcileHuman(d GoalLoopDefinition, l GoalLoopLedger, e *GoalLoopEvaluation) {
	old := e.Criteria
	e.Criteria = []EvalCriterion{}
	humanPending := false
	automatedMet := true
	for _, criterion := range d.AcceptanceCriteria {
		c := EvalCriterion{ID: criterion.ID, Evidence: "not assessed"}
		for _, entry := range old {
			if entry.ID == criterion.ID {
				c = entry
				break
			}
		}
		if criterion.VerifyKind == "human" {
			if approval := l.Verification(criterion); approval != nil {
				c.Met = true
				c.Evidence = "Verified by " + approval.VerifiedBy + ": " + approval.Evidence
			} else {
				c.Met = false
				c.Evidence = "Awaiting human verification"
				humanPending = true
			}
		} else if !c.Met {
			automatedMet = false
		}
		e.Criteria = append(e.Criteria, c)
	}
	if humanPending && automatedMet {
		e.Verdict = "blocked"
		e.Feedback = "Work is ready for human verification. Record evidence for the human criteria, then Resume."
	} else if e.Verdict == "achieved" {
		for _, c := range e.Criteria {
			if !c.Met {
				e.Verdict = "continue"
				break
			}
		}
	}
	met := 0
	for _, c := range e.Criteria {
		if c.Met {
			met++
		}
	}
	e.ProgressPct = 0
	if len(e.Criteria) > 0 {
		e.ProgressPct = uint32(met * 100 / len(e.Criteria))
	}
}
func RecordProgress(l *GoalLoopLedger, e GoalLoopEvaluation) bool {
	l.NextAction = e.Feedback
	unmet := [][2]string{}
	for _, c := range e.Criteria {
		if !c.Met {
			unmet = append(unmet, [2]string{c.ID, strings.TrimSpace(c.Evidence)})
		}
	}
	sort.Slice(unmet, func(i, j int) bool {
		if unmet[i][0] != unmet[j][0] {
			return unmet[i][0] < unmet[j][0]
		}
		return unmet[i][1] < unmet[j][1]
	})
	raw, _ := sourceJSON(unmet)
	signature := string(raw)
	if len(unmet) == 0 {
		l.RepeatedFailures = 0
	} else if l.LastFailureSignature == signature {
		l.RepeatedFailures++
	} else {
		l.RepeatedFailures = 1
	}
	l.LastFailureSignature = signature
	return l.RepeatedFailures >= 2
}
func MissingRequiredProof(required bool, status *string) bool {
	return required && (status == nil || *status != "passed")
}
