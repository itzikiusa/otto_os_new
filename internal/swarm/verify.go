package swarm

import (
	"context"
	"encoding/json"

	"otto/internal/orderedjson"
	"otto/internal/swarmrepo"
	"otto/internal/textutil"
)

type Verdict struct {
	TargetMet bool              `json:"target_met"`
	Blocker   bool              `json:"blocker"`
	Severity  string            `json:"severity"`
	Measured  *string           `json:"measured"`
	Summary   string            `json:"summary"`
	Findings  []json.RawMessage `json:"findings"`
}

// ParseVerdict selects the first full source Value carrying target_met, even
// when its type is wrong. A malformed judgment stays a blocking miss.
func ParseVerdict(reply string) *Verdict {
	var raw json.RawMessage
	_, _ = textutil.ExtractJSONRawWhere(reply, func(candidate string) bool {
		value, e := orderedjson.Decode([]byte(candidate))
		if e != nil {
			return false
		}
		object, ok := value.(*orderedjson.Object)
		if !ok {
			return false
		}
		if _, ok = object.Get("target_met"); !ok {
			return false
		}
		raw, e = orderedjson.Marshal(value)
		return e == nil
	})
	if raw == nil {
		return nil
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	out := &Verdict{Blocker: true, Findings: []json.RawMessage{}}
	_ = json.Unmarshal(fields["target_met"], &out.TargetMet)
	var blocker bool
	if json.Unmarshal(fields["blocker"], &blocker) == nil && string(fields["blocker"]) != "null" {
		out.Blocker = blocker
	}
	_ = json.Unmarshal(fields["severity"], &out.Severity)
	var measured string
	if json.Unmarshal(fields["measured"], &measured) == nil && string(fields["measured"]) != "null" {
		out.Measured = &measured
	}
	_ = json.Unmarshal(fields["summary"], &out.Summary)
	var findings []json.RawMessage
	if json.Unmarshal(fields["findings"], &findings) == nil && findings != nil {
		out.Findings = findings
	}
	return out
}
func VerdictOK(text string) bool { return ParseVerdict(text) != nil }

type Decision uint8

const (
	Pass Decision = iota
	Warned
	RequestFix
	Unmet
)

type FixOutcome uint8

const (
	FixCompleted FixOutcome = iota
	FixFailed
)

func Classify(goal swarmrepo.SwarmGoal, v Verdict, iterations int64) Decision {
	if v.TargetMet {
		return Pass
	}
	if !goal.Blocking {
		return Warned
	}
	if iterations < goal.MaxRetries {
		return RequestFix
	}
	if v.Blocker {
		return Unmet
	}
	return Warned
}

type GoalResult struct {
	GoalID string
	Status string
}
type VerifySummary struct {
	Cancelled, Blocked bool
	Results            []GoalResult
	MergeStatus        *string
}

// VerifyOps is the source pure engine's I/O boundary. Production must provide
// actual repo/leader/dev/merge operations; this interface does not supply any
// default successful operation or make the controller mounted.
type VerifyOps interface {
	VerifyGoal(context.Context, swarmrepo.SwarmGoal, uint32) *Verdict
	RequestFix(context.Context, swarmrepo.SwarmGoal, Verdict) FixOutcome
	MergeBack(context.Context) string
	Record(context.Context, swarmrepo.SwarmGoal, string, int64, *Verdict)
	RecordIterations(context.Context, swarmrepo.SwarmGoal, int64)
	PostVerdict(context.Context, swarmrepo.SwarmGoal, Verdict)
	Escalate(context.Context, swarmrepo.SwarmGoal, string)
	Cancelled() bool
	OverBudget(context.Context) bool
}

func RunVerification(ctx context.Context, goals []swarmrepo.SwarmGoal, ops VerifyOps) VerifySummary {
	summary := VerifySummary{Results: []GoalResult{}}
	for _, goal := range goals {
		if ops.Cancelled() {
			summary.Cancelled = true
			return summary
		}
		switch goal.Status {
		case "passed", "warned", "unmet", "error":
			summary.Blocked = summary.Blocked || goal.Blocking && (goal.Status == "unmet" || goal.Status == "error")
			summary.Results = append(summary.Results, GoalResult{goal.ID, goal.Status})
			continue
		}
		iterations := goal.Iterations
		scrutiny := uint32(iterations + 1)
		status := ""
		for status == "" {
			if ops.Cancelled() {
				summary.Cancelled = true
				return summary
			}
			verdict := ops.VerifyGoal(ctx, goal, scrutiny)
			if ops.Cancelled() {
				summary.Cancelled = true
				return summary
			}
			if verdict == nil {
				ops.Record(ctx, goal, "error", iterations, nil)
				if goal.Blocking {
					summary.Blocked = true
					ops.Escalate(ctx, goal, "required verification produced no verdict")
				}
				status = "error"
				break
			}
			v := *verdict
			ops.PostVerdict(ctx, goal, v)
			switch Classify(goal, v, iterations) {
			case Pass:
				ops.Record(ctx, goal, "passed", iterations, &v)
				status = "passed"
			case Warned:
				ops.Record(ctx, goal, "warned", iterations, &v)
				status = "warned"
			case Unmet:
				ops.Record(ctx, goal, "unmet", iterations, &v)
				ops.Escalate(ctx, goal, "goal could not be achieved")
				summary.Blocked = true
				status = "unmet"
			case RequestFix:
				if summary.Blocked {
					ops.Record(ctx, goal, "unmet", iterations, &v)
					status = "unmet"
					break
				}
				if ops.OverBudget(ctx) {
					ops.Record(ctx, goal, "unmet", iterations, &v)
					ops.Escalate(ctx, goal, "budget exhausted before the goal was met")
					summary.Blocked = true
					status = "unmet"
					break
				}
				fixed := ops.RequestFix(ctx, goal, v)
				if ops.Cancelled() {
					summary.Cancelled = true
					return summary
				}
				if fixed == FixCompleted {
					iterations++
					scrutiny++
					ops.RecordIterations(ctx, goal, iterations)
				} else {
					ops.Record(ctx, goal, "unmet", iterations, &v)
					ops.Escalate(ctx, goal, "could not run the fix turn")
					summary.Blocked = true
					status = "unmet"
				}
			}
		}
		summary.Results = append(summary.Results, GoalResult{goal.ID, status})
	}
	summary.Cancelled = ops.Cancelled()
	if !summary.Cancelled && !summary.Blocked {
		status := ops.MergeBack(ctx)
		summary.Cancelled = status == "cancelled" || ops.Cancelled()
		summary.Blocked = status != "merged" && status != "up_to_date"
		summary.MergeStatus = &status
	}
	return summary
}
