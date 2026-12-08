package workflows

import (
	"fmt"
	"otto/internal/agentrun"
	"otto/internal/chronotime"
	"strings"
	"time"
	"unicode"
)

// Phase feed follows workflow_engine.rs PhaseFeed. Transcript snapshots come
// from the real incremental step probe; this code only folds their presentation.
type agentStepSnapshot struct {
	Subagents []agentrun.SubagentInfo
	Progress  *time.Time
}
type agentPhaseFeed struct {
	provider      string
	lastKey       [3]any
	loggedAt      map[[3]any]time.Time
	handoffLogged bool
	lastProbe     *time.Time
	subagents     []SubagentActivity
	lastProgress  *chronotime.Time
	pending       int
	runningID     string
}

func newAgentPhaseFeed(provider string) *agentPhaseFeed {
	return &agentPhaseFeed{provider: provider, lastKey: agentrun.PhaseKey(agentrun.Phase{Kind: agentrun.PhaseBooting}), loggedAt: map[[3]any]time.Time{}, subagents: []SubagentActivity{}}
}
func agentActivityTime(t *time.Time) *chronotime.Time {
	if t == nil {
		return nil
	}
	v, e := chronotime.FromTime(*t)
	if e != nil {
		return nil
	}
	return &v
}
func agentTakeChars(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
func (f *agentPhaseFeed) onPhase(p agentrun.Phase, now time.Time, probe func() *agentStepSnapshot) ([]string, *NodeActivity) {
	key := agentrun.PhaseKey(p)
	if key == f.lastKey {
		return nil, nil
	}
	f.lastKey = key
	if p.Kind == agentrun.PhaseSubagents || f.lastProbe == nil || now.Sub(*f.lastProbe) >= 5*time.Second {
		stamp := now
		f.lastProbe = &stamp
		if probe != nil {
			if snap := probe(); snap != nil {
				f.runningID = ""
				f.subagents = make([]SubagentActivity, 0, len(snap.Subagents))
				for _, s := range snap.Subagents {
					if f.runningID == "" && s.Status == agentrun.SubagentRunning {
						f.runningID = s.ID
					}
					f.subagents = append(f.subagents, SubagentActivity{ID: agentTakeChars(s.ID, 64), Description: agentTakeChars(s.Description, 80), Status: string(s.Status), StartedAt: agentActivityTime(s.StartedAt), FinishedAt: agentActivityTime(s.FinishedAt)})
				}
				f.lastProgress = agentActivityTime(snap.Progress)
			}
		}
	}
	line := agentrun.PhaseLine(p, f.provider)
	if p.Kind == agentrun.PhaseSubagents && p.Done > 0 {
		for i := len(f.subagents) - 1; i >= 0; i-- {
			if f.subagents[i].Status == "done" {
				line += " (" + f.subagents[i].Description + " ✓)"
				break
			}
		}
	}
	holds := p.Kind == agentrun.PhaseIdleConfirming || p.Kind == agentrun.PhaseHandoffMissingGrace || p.Kind == agentrun.PhaseHandoffWrittenWaiting && p.Pending > 0 || p.Kind == agentrun.PhaseBashLinger
	f.pending = 0
	switch p.Kind {
	case agentrun.PhaseHandoffWrittenWaiting, agentrun.PhaseBashLinger:
		f.pending = p.Pending
	case agentrun.PhaseSubagents:
		f.pending = p.Running
	}
	logs := []string{}
	if !f.handoffLogged && (p.Kind == agentrun.PhaseIdleConfirming || p.Kind == agentrun.PhaseHandoffWrittenWaiting) {
		f.handoffLogged = true
		logs = append(logs, "📄 handoff file written")
	}
	if at, ok := f.loggedAt[key]; !ok || now.Sub(at) >= 5*time.Second {
		f.loggedAt[key] = now
		logs = append(logs, line)
	}
	var reason *string
	if holds {
		v := agentTakeChars(line, 200)
		reason = &v
	}
	n := min(40, len(f.subagents))
	subs := append([]SubagentActivity{}, f.subagents[:n]...)
	updated, _ := chronotime.FromTime(now)
	phase := strings.TrimSpace(strings.TrimLeftFunc(line, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }))
	return logs, &NodeActivity{Phase: agentTakeChars(phase, 200), UpdatedAt: updated, LastProgressAt: f.lastProgress, PendingTasks: uint32(f.pending), Subagents: subs, HoldReason: reason}
}
func (f *agentPhaseFeed) completionLine(via agentrun.CompleteVia) string {
	switch via {
	case agentrun.HandoffAndIdleTurn:
		return "✓ step complete (handoff + idle turn)"
	case agentrun.CodexTaskComplete:
		return "✓ step complete (codex task_complete + handoff)"
	case agentrun.IdleTurnNoHandoff:
		return "⚠ handoff file missing — accepted the agent's final reply after 90s idle"
	case agentrun.HandoffLingerComplete:
		suffix := "s"
		if f.pending == 1 {
			suffix = ""
		}
		return fmt.Sprintf("⚠ handoff written; %d sub-agent%s never reported after 15m — moving on", f.pending, suffix)
	case agentrun.BashLingerComplete:
		id := f.runningID
		if id == "" {
			id = "(unknown)"
		}
		return "⚠ background task " + id + " never finished after 15m — moving on"
	case agentrun.QuietFallback:
		return "⚠ legacy completion record: silence fallback (no longer accepted)"
	default:
		return ""
	}
}
