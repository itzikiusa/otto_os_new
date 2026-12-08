package agentrun

import (
	"strings"
	"testing"
	"time"
)

func TestSourceTurnPolicySubmissionAndStrictResult(t *testing.T) {
	for _, c := range []struct {
		live int
		want time.Duration
	}{{0, 45 * time.Second}, {9, 45 * time.Second}, {25, 55 * time.Second}, {1000, 180 * time.Second}} {
		if got := SubmitConfirmFor(c.live); got != c.want {
			t.Fatal(c, got)
		}
	}
	if normalizeWS("a\n\n  b\tc  ") != "a b c" {
		t.Fatal("normalization")
	}
	if ConfirmNeedle("do it") != "do it" {
		t.Fatal("short needle")
	}
	prompt := "[workflow context] read the files. Now write the leaderboard tests for the tournament feature in module X."
	needle := ConfirmNeedle(prompt)
	if needle == "" || !strings.Contains(normalizeWS(prompt), needle) || strings.HasPrefix(needle, "[workflow context]") {
		t.Fatal(needle)
	}
	if !userTextHas(&prompt, needle) || userTextHas(str("other turn"), needle) || userTextHas(nil, needle) || userTextHas(str(""), needle) {
		t.Fatal("prompt boundary")
	}
	echo := "Now write a response to the user. Keep going until the task is fully resolved. Remember to use skills"
	if !IsInjectedReminderEcho(echo) || IsInjectedReminderEcho("I rewrote the legacy test suite; relevant skills helped.") || IsInjectedReminderEcho("   ") {
		t.Fatal("reminder guard")
	}
	for _, via := range []CompleteVia{IdleTurnNoHandoff, QuietFallback} {
		if got := gateValidatedResult(complete("partial reply", via), true, false); got.Kind != VerdictFailed {
			t.Fatal(got)
		}
	}
	for _, c := range []struct{ required, present bool }{{true, true}, {false, false}} {
		if got := gateValidatedResult(complete("[]", IdleTurnNoHandoff), c.required, c.present); got.Kind != VerdictComplete {
			t.Fatal(got)
		}
	}
	for _, phase := range []Phase{{Kind: PhaseHandoffWrittenWaiting, Pending: 1}, {Kind: PhaseIdleConfirming}, {Kind: PhaseHandoffMissingGrace}, {Kind: PhaseBashLinger, Pending: 1}} {
		if StallTripFires(phase, 1, 6*time.Minute, 5*time.Minute) {
			t.Fatal(phase)
		}
	}
	if StallTripFires(Phase{Kind: PhaseSubagents, Running: 2}, 2, 30*time.Second, 5*time.Minute) || !StallTripFires(Phase{Kind: PhaseSubagents, Running: 2}, 2, 6*time.Minute, 5*time.Minute) || !StallTripFires(Phase{Kind: PhaseWorking}, 0, 6*time.Minute, 5*time.Minute) {
		t.Fatal("stall progress clock")
	}
}
