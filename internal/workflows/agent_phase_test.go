package workflows

import (
	"otto/internal/agentrun"
	"strings"
	"testing"
	"time"
)

func TestWorkflowAgentPhaseIdentityProbeAndHandoff(t *testing.T) {
	f := newAgentPhaseFeed("claude")
	now := time.Unix(100, 0)
	probes := 0
	probe := func() *agentStepSnapshot {
		probes++
		return &agentStepSnapshot{Subagents: []agentrun.SubagentInfo{{ID: "child", Description: "review", Status: agentrun.SubagentDone}}}
	}
	if logs, a := f.onPhase(agentrun.Phase{Kind: agentrun.PhaseBooting}, now, probe); len(logs) != 0 || a != nil || probes != 0 {
		t.Fatal(logs, a, probes)
	}
	logs, a := f.onPhase(agentrun.Phase{Kind: agentrun.PhaseWorking}, now, probe)
	if len(logs) != 1 || logs[0] != "⚙ working" || a.Phase != "working" || probes != 1 {
		t.Fatal(logs, a, probes)
	}
	f.onPhase(agentrun.Phase{Kind: agentrun.PhasePromptAccepted}, now.Add(time.Second), probe)
	logs, a = f.onPhase(agentrun.Phase{Kind: agentrun.PhaseWorking}, now.Add(2*time.Second), probe)
	if len(logs) != 0 || a == nil || probes != 1 {
		t.Fatal("identity floor must retain activity", logs, a, probes)
	}
	logs, a = f.onPhase(agentrun.Phase{Kind: agentrun.PhaseSubagents, Done: 1}, now.Add(3*time.Second), probe)
	if probes != 2 || len(logs) != 1 || !strings.HasSuffix(logs[0], "(review ✓)") || a.PendingTasks != 0 {
		t.Fatal(logs, a, probes)
	}
	logs, a = f.onPhase(agentrun.Phase{Kind: agentrun.PhaseIdleConfirming, Left: 20 * time.Second}, now.Add(4*time.Second), probe)
	if len(logs) != 2 || logs[0] != "📄 handoff file written" || a.HoldReason == nil {
		t.Fatal(logs, a)
	}
	logs, a = f.onPhase(agentrun.Phase{Kind: agentrun.PhaseIdleConfirming, Left: time.Second}, now.Add(10*time.Second), probe)
	if len(logs) != 0 || a != nil {
		t.Fatal("countdown changed identity", logs, a)
	}
	logs, a = f.onPhase(agentrun.Phase{Kind: agentrun.PhaseHandoffWrittenWaiting}, now.Add(11*time.Second), probe)
	if len(logs) != 1 || a.HoldReason != nil || probes != 3 {
		t.Fatal(logs, a, probes)
	}
}

func TestWorkflowAgentActivityBoundsAndCompletion(t *testing.T) {
	f := newAgentPhaseFeed("claude")
	subs := make([]agentrun.SubagentInfo, 41)
	for i := range subs {
		subs[i] = agentrun.SubagentInfo{ID: strings.Repeat("界", 70), Description: strings.Repeat("文", 90), Status: agentrun.SubagentRunning}
	}
	_, a := f.onPhase(agentrun.Phase{Kind: agentrun.PhaseSubagents, Running: 41}, time.Unix(100, 0), func() *agentStepSnapshot { return &agentStepSnapshot{Subagents: subs} })
	if len(a.Subagents) != 40 || len([]rune(a.Subagents[0].ID)) != 64 || len([]rune(a.Subagents[0].Description)) != 80 || a.PendingTasks != 41 {
		t.Fatal(a)
	}
	f.pending = 1
	if got := f.completionLine(agentrun.HandoffLingerComplete); got != "⚠ handoff written; 1 sub-agent never reported after 15m — moving on" {
		t.Fatal(got)
	}
	f.pending = 2
	if got := f.completionLine(agentrun.HandoffLingerComplete); got != "⚠ handoff written; 2 sub-agents never reported after 15m — moving on" {
		t.Fatal(got)
	}
	for via, want := range map[agentrun.CompleteVia]string{
		agentrun.HandoffAndIdleTurn: "✓ step complete (handoff + idle turn)",
		agentrun.CodexTaskComplete:  "✓ step complete (codex task_complete + handoff)",
		agentrun.IdleTurnNoHandoff:  "⚠ handoff file missing — accepted the agent's final reply after 90s idle",
		agentrun.BashLingerComplete: "⚠ background task " + strings.Repeat("界", 70) + " never finished after 15m — moving on",
		agentrun.QuietFallback:      "⚠ legacy completion record: silence fallback (no longer accepted)",
	} {
		if got := f.completionLine(via); got != want {
			t.Fatal(via, got)
		}
	}
}
