package agentrun

import (
	"otto/internal/transcript"
	"testing"
	"time"
)

func str(s string) *string { return &s }
func TestSourceOracleNativeEndRequiresNoPendingAndFreshBaseline(t *testing.T) {
	now := time.Now()
	scan := transcript.ClaudeScan{CompletedTurns: 1, TailIsAssistantEndTurn: true, LastTurnText: str("final"), Pending: []transcript.PendingTask{{ID: "a", Kind: transcript.TaskAgent}, {ID: "b", Kind: transcript.TaskAgent}}}
	var clock OracleClock
	v := Verdict("claude", &scan, nil, nil, &clock, now, OracleOptions{})
	if v.Kind != VerdictWorking || v.Phase.Kind != PhaseSubagents || v.Phase.Running != 2 {
		t.Fatal(v)
	}
	scan.Pending = nil
	clock = OracleClock{}
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now, OracleOptions{BaselineTurns: 1}); v.Kind != VerdictWorking || v.Phase.Kind != PhaseHandoffWrittenWaiting {
		t.Fatal(v)
	}
	clock = OracleClock{}
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now, OracleOptions{}); v.Phase.Kind != PhaseIdleConfirming {
		t.Fatal(v)
	}
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(IdleConfirm), OracleOptions{}); v.Kind != VerdictComplete || v.Text != "handoff" || v.Via != HandoffAndIdleTurn {
		t.Fatal(v)
	}
}
func TestSourceOracleMissingHandoffGraceAndProviderAuthority(t *testing.T) {
	now := time.Now()
	scan := transcript.ClaudeScan{CompletedTurns: 1, TailIsAssistantEndTurn: true, LastTurnText: str("final")}
	var clock OracleClock
	if v := Verdict("claude", &scan, nil, nil, &clock, now, OracleOptions{}); v.Phase.Kind != PhaseHandoffMissingGrace {
		t.Fatal(v)
	}
	if v := Verdict("claude", &scan, nil, nil, &clock, now.Add(HandoffMissingGrace), OracleOptions{}); v.Kind != VerdictComplete || v.Text != "final" || v.Via != IdleTurnNoHandoff {
		t.Fatal(v)
	}
	for _, p := range []string{"agy", "custom"} {
		clock = OracleClock{}
		if v := Verdict(p, nil, nil, nil, &clock, now, OracleOptions{}); v.Kind != VerdictWorking {
			t.Fatal(v)
		}
		if v := Verdict(p, nil, nil, str(" done "), &clock, now, OracleOptions{}); v.Kind != VerdictComplete || v.Text != "done" {
			t.Fatal(v)
		}
	}
	x := transcript.CodexScan{TurnComplete: false}
	clock = OracleClock{}
	if v := Verdict("codex", &scan, &x, nil, &clock, now, OracleOptions{}); v.Phase.Kind != PhaseWorking {
		t.Fatal("wrong provider scan used", v)
	}
	scan.APIError = str("API Error: quota")
	if v := Verdict("claude", &scan, nil, str("done"), &clock, now, OracleOptions{}); v.Kind != VerdictFailed || v.Error != "API Error: quota" {
		t.Fatal(v)
	}
}
func TestSourceOracleIdleConfirmSeparateMessageAndChildAnchors(t *testing.T) {
	now := time.Now()
	scan := transcript.ScanClaude(`{"type":"assistant","timestamp":"2026-09-12T08:16:42Z","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}}`)
	var clock OracleClock
	opts := OracleOptions{}
	Verdict("claude", &scan, nil, str("handoff"), &clock, now, opts)
	moved := now.Add(-time.Minute)
	opts.SubagentMovedAt = &moved
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(IdleConfirm), opts); v.Kind != VerdictWorking || v.Phase.Left != IdleConfirm {
		t.Fatal(v)
	}
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(2*IdleConfirm), opts); v.Kind != VerdictComplete {
		t.Fatal(v)
	}
	scan.LastMessageAt = transcript.ParseTimestamp("2026-09-12T08:16:43Z")
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(3*IdleConfirm), opts); v.Kind != VerdictWorking {
		t.Fatal(v)
	}
}
func TestSourceOracleBashClockSurvivesPingAndHandoffCap(t *testing.T) {
	now := time.Now()
	scan := transcript.ClaudeScan{CompletedTurns: 1, TailIsAssistantEndTurn: true, LastTurnText: str("done"), Pending: []transcript.PendingTask{{ID: "b", Kind: transcript.TaskBash}}}
	var clock OracleClock
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now, OracleOptions{}); v.Phase.Kind != PhaseBashLinger || v.Phase.Pending != 1 {
		t.Fatal(v)
	}
	scan.TailIsAssistantEndTurn = false
	Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(4*time.Minute), OracleOptions{})
	scan.TailIsAssistantEndTurn = true
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(BashLingerCap), OracleOptions{}); v.Kind != VerdictComplete || v.Via != BashLingerComplete {
		t.Fatal(v)
	}
	clock = OracleClock{}
	old := time.Now().Add(-16 * time.Minute)
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now, OracleOptions{HandoffMTime: &old}); v.Kind != VerdictComplete || v.Via != HandoffLingerComplete {
		t.Fatal(v)
	}
	clock = OracleClock{}
	if v := Verdict("claude", &scan, nil, nil, &clock, now, OracleOptions{HandoffMTime: &old}); v.Phase.Kind != PhaseBashLinger {
		t.Fatal(v)
	}
}
func TestSourceOracleOpenHandoffQueueBoundAndCodexAbort(t *testing.T) {
	now := time.Now()
	scan := transcript.ClaudeScan{Pending: []transcript.PendingTask{{ID: "a", Kind: transcript.TaskAgent}}}
	var clock OracleClock
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now, OracleOptions{}); v.Phase.Kind != PhaseHandoffWrittenWaiting {
		t.Fatal(v)
	}
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(HandoffLingerCap), OracleOptions{}); v.Kind != VerdictComplete || v.Via != HandoffLingerComplete {
		t.Fatal(v)
	}
	clock = OracleClock{}
	scan = transcript.ClaudeScan{CompletedTurns: 1, TailEvidenceIsQueueOnly: true}
	Verdict("claude", &scan, nil, nil, &clock, now, OracleOptions{})
	if v := Verdict("claude", &scan, nil, nil, &clock, now.Add(QueueOnlyBound), OracleOptions{}); v.Phase.Kind != PhaseHandoffMissingGrace {
		t.Fatal(v)
	}
	clock = OracleClock{}
	x := transcript.CodexScan{AbortedAt: transcript.ParseTimestamp("2026-09-12T08:00:00Z")}
	Verdict("codex", nil, &x, nil, &clock, now, OracleOptions{})
	if v := Verdict("codex", nil, &x, nil, &clock, now.Add(HandoffMissingGrace), OracleOptions{}); v.Kind != VerdictFailed || v.Error != "codex turn aborted" {
		t.Fatal(v)
	}
	x.LatestTurn = str("new")
	x.TurnComplete = true
	x.LastAgentMessage = str("new result")
	if v := Verdict("codex", nil, &x, str("handoff"), &clock, now.Add(HandoffMissingGrace), OracleOptions{}); v.Phase.Kind != PhaseIdleConfirming {
		t.Fatal(v)
	}
	if v := Verdict("codex", nil, &x, str("handoff"), &clock, now.Add(HandoffMissingGrace+IdleConfirm), OracleOptions{}); v.Via != CodexTaskComplete || v.Text != "handoff" {
		t.Fatal(v)
	}
}
