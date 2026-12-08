package agentrun

import (
	"otto/internal/chronotime"
	"otto/internal/transcript"
	"reflect"
	"strings"
	"time"
)

const (
	IdleConfirm         = 20 * time.Second
	HandoffMissingGrace = 90 * time.Second
	HandoffLingerCap    = 15 * time.Minute
	BashLingerCap       = 15 * time.Minute
	QueueOnlyBound      = 60 * time.Second
	NudgeAfter          = 10 * time.Second
)

type PhaseKind string

const (
	PhaseBooting               PhaseKind = "booting"
	PhasePromptAccepted        PhaseKind = "prompt-accepted"
	PhaseWorking               PhaseKind = "working"
	PhaseSubagents             PhaseKind = "subagents"
	PhaseIdleConfirming        PhaseKind = "idle-confirming"
	PhaseHandoffWrittenWaiting PhaseKind = "handoff-written-waiting"
	PhaseHandoffMissingGrace   PhaseKind = "handoff-missing-grace"
	PhaseBashLinger            PhaseKind = "bash-linger"
)

type Phase struct {
	Kind                   PhaseKind
	Running, Done, Pending int
	Left                   time.Duration
}
type CompleteVia string

const (
	HandoffAndIdleTurn    CompleteVia = "handoff-and-idle-turn"
	IdleTurnNoHandoff     CompleteVia = "idle-turn-no-handoff"
	HandoffLingerComplete CompleteVia = "handoff-linger-cap"
	BashLingerComplete    CompleteVia = "bash-linger-cap"
	CodexTaskComplete     CompleteVia = "codex-task-complete"
	QuietFallback         CompleteVia = "quiet-fallback" // compatibility; silence never emits it
)

type VerdictKind uint8

const (
	VerdictWorking VerdictKind = iota
	VerdictComplete
	VerdictFailed
)

type TurnVerdict struct {
	Kind  VerdictKind
	Phase Phase
	Text  string
	Via   CompleteVia
	Error string
}
type OracleClock struct {
	EndTurnSince, HandoffSince, IdleSince *time.Time
	IdleAnchor                            *chronotime.Time
	IdleSubAnchor                         *time.Time
	IdleOrdinal                           uint64
	BashOnlySince                         *time.Time
	BashOnlyIDs                           []string
	QueueOnlySince                        *time.Time
	QueueAnchor                           *chronotime.Time
	Nudged                                bool
	AbortedSince                          *time.Time
}
type OracleOptions struct {
	BaselineTurns, BaselineOrdinal uint64
	HandoffMTime, SubagentMovedAt  *time.Time
}

func working(kind PhaseKind) TurnVerdict {
	return TurnVerdict{Kind: VerdictWorking, Phase: Phase{Kind: kind}}
}
func complete(text string, via CompleteVia) TurnVerdict {
	return TurnVerdict{Kind: VerdictComplete, Text: text, Via: via}
}
func failed(text string) TurnVerdict { return TurnVerdict{Kind: VerdictFailed, Error: text} }
func setTime(p **time.Time, now time.Time) time.Time {
	if *p == nil {
		copy := now
		*p = &copy
	}
	return **p
}
func elapsed(now, since time.Time) time.Duration {
	d := now.Sub(since)
	if d < 0 {
		return 0
	}
	return d
}
func sameChrono(a, b *chronotime.Time) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Equal(*b)
}
func sameTime(a, b *time.Time) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Equal(*b)
}
func cloneChrono(t *chronotime.Time) *chronotime.Time {
	if t == nil {
		return nil
	}
	v := *t
	return &v
}
func cloneTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := *t
	return &v
}

// Verdict applies the source's ordered completion rules. A transcript absence
// is unknown, not idle; only the handoff can complete a provider with no scan.
func Verdict(provider string, claude *transcript.ClaudeScan, codex *transcript.CodexScan, handoff *string, clock *OracleClock, now time.Time, opts OracleOptions) TurnVerdict {
	switch provider {
	case "claude":
		codex = nil
	case "codex":
		claude = nil
	}
	var text string
	if handoff != nil {
		text = strings.TrimSpace(*handoff)
	}
	hasHandoff := text != ""
	if claude == nil && codex == nil {
		if hasHandoff {
			return complete(text, HandoffAndIdleTurn)
		}
		return working(PhaseWorking)
	}
	if claude != nil && claude.APIError != nil {
		return failed(*claude.APIError)
	}
	ended := false
	if claude != nil {
		if claude.TailEvidenceIsQueueOnly {
			if clock.QueueOnlySince == nil || !sameChrono(clock.QueueAnchor, claude.LastMessageAt) {
				clock.QueueOnlySince = cloneTime(&now)
				clock.QueueAnchor = cloneChrono(claude.LastMessageAt)
			}
		} else {
			clock.QueueOnlySince = nil
			clock.QueueAnchor = nil
		}
		queueExpired := clock.QueueOnlySince != nil && elapsed(now, *clock.QueueOnlySince) >= QueueOnlyBound
		ended = claude.CompletedTurns > opts.BaselineTurns && (claude.TailIsAssistantEndTurn || queueExpired) && len(claude.Pending) == 0
	} else if codex != nil {
		if codex.LatestTurn == nil && codex.AbortedAt != nil {
			if elapsed(now, setTime(&clock.AbortedSince, now)) >= HandoffMissingGrace {
				return failed("codex turn aborted")
			}
		} else {
			clock.AbortedSince = nil
		}
		ended = codex.TurnComplete
	}
	if ended && hasHandoff {
		var anchor *chronotime.Time
		if claude != nil {
			anchor = claude.LastMessageAt
		}
		ordinal := uint64(0)
		if codex != nil {
			ordinal = codex.LastEventOrdinal
		}
		if clock.IdleSince == nil || !sameChrono(clock.IdleAnchor, anchor) || !sameTime(clock.IdleSubAnchor, opts.SubagentMovedAt) || clock.IdleOrdinal != ordinal {
			clock.IdleSince = cloneTime(&now)
			clock.IdleAnchor = cloneChrono(anchor)
			clock.IdleSubAnchor = cloneTime(opts.SubagentMovedAt)
			clock.IdleOrdinal = ordinal
		}
		d := elapsed(now, *clock.IdleSince)
		if d >= IdleConfirm {
			via := HandoffAndIdleTurn
			if codex != nil {
				via = CodexTaskComplete
			}
			return complete(text, via)
		}
		v := working(PhaseIdleConfirming)
		v.Phase.Left = IdleConfirm - d
		return v
	}
	clock.IdleSince = nil
	if ended {
		d := elapsed(now, setTime(&clock.EndTurnSince, now))
		if d >= HandoffMissingGrace {
			final := ""
			if claude != nil && claude.LastTurnText != nil {
				final = *claude.LastTurnText
			} else if codex != nil && codex.LastAgentMessage != nil {
				final = *codex.LastAgentMessage
			}
			return complete(final, IdleTurnNoHandoff)
		}
		v := working(PhaseHandoffMissingGrace)
		v.Phase.Left = HandoffMissingGrace - d
		return v
	}
	clock.EndTurnSince = nil
	handoffSince := func() time.Time {
		if clock.HandoffSince == nil {
			since := now
			if opts.HandoffMTime != nil {
				age := time.Since(*opts.HandoffMTime)
				if age > 0 {
					since = now.Add(-age)
				}
			}
			clock.HandoffSince = &since
		}
		return *clock.HandoffSince
	}
	if claude != nil {
		bashOnly := claude.TailIsAssistantEndTurn && len(claude.Pending) > 0
		ids := []string{}
		for _, p := range claude.Pending {
			if p.Kind != transcript.TaskBash {
				bashOnly = false
			}
			ids = append(ids, p.ID)
		}
		if bashOnly {
			if !reflect.DeepEqual(clock.BashOnlyIDs, ids) {
				clock.BashOnlySince = nil
				clock.BashOnlyIDs = ids
			}
			d := elapsed(now, setTime(&clock.BashOnlySince, now))
			handoffExpired := hasHandoff && elapsed(now, handoffSince()) >= HandoffLingerCap
			if d >= BashLingerCap || handoffExpired {
				final := text
				if !hasHandoff && claude.LastTurnText != nil {
					final = *claude.LastTurnText
				}
				via := HandoffLingerComplete
				if d >= BashLingerCap {
					via = BashLingerComplete
				}
				return complete(final, via)
			}
			v := working(PhaseBashLinger)
			v.Phase.Pending = len(claude.Pending)
			v.Phase.Left = BashLingerCap - d
			return v
		}
		if len(claude.Pending) == 0 {
			clock.BashOnlySince = nil
			clock.BashOnlyIDs = nil
		}
	}
	if hasHandoff {
		if elapsed(now, handoffSince()) >= HandoffLingerCap {
			return complete(text, HandoffLingerComplete)
		}
		v := working(PhaseHandoffWrittenWaiting)
		if claude != nil {
			v.Phase.Pending = len(claude.Pending)
		}
		return v
	}
	clock.HandoffSince = nil
	running, done := 0, 0
	if claude != nil {
		running = len(claude.Pending)
		for _, status := range claude.Notified {
			if status == "completed" {
				done++
			}
		}
	}
	if running > 0 || done > 0 {
		v := working(PhaseSubagents)
		v.Phase.Running = running
		v.Phase.Done = done
		return v
	}
	return working(PhaseWorking)
}
func StallTripApplies(phase Phase) bool {
	return phase.Kind == PhaseWorking || phase.Kind == PhaseSubagents
}
func StallTripFires(phase Phase, pending int, sinceProgress, stuckAfter time.Duration) bool {
	return StallTripApplies(phase) && sinceProgress >= stuckAfter
}
