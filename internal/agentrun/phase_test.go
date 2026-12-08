package agentrun

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSourcePhaseLinesAndIdentity(t *testing.T) {
	for _, c := range []struct {
		p    Phase
		want string
	}{
		{Phase{Kind: PhaseBooting}, "⏳ starting claude session"}, {Phase{Kind: PhasePromptAccepted}, "✉ prompt accepted"}, {Phase{Kind: PhaseWorking}, "⚙ working"},
		{Phase{Kind: PhaseSubagents, Running: 2, Done: 1}, "🧩 sub-agents: 2 running · 1 done"},
		{Phase{Kind: PhaseIdleConfirming, Left: 12 * time.Second}, "⏸ agent idle — confirming completion (20s)"},
		{Phase{Kind: PhaseHandoffWrittenWaiting, Pending: 3}, "⚠ handoff written but 3 tasks still pending — waiting (up to 15m)"},
		{Phase{Kind: PhaseHandoffWrittenWaiting}, "📄 handoff written — waiting for the turn to end (up to 15m)"},
		{Phase{Kind: PhaseHandoffMissingGrace}, "⏸ handoff file missing — waiting up to 90s for the agent's final reply"},
		{Phase{Kind: PhaseBashLinger}, "⏸ background task still running — waiting up to 15m"},
	} {
		if got := PhaseLine(c.p, "claude"); got != c.want {
			t.Fatal(got, c.want)
		}
	}
	if phaseKey(Phase{Kind: PhaseIdleConfirming, Left: 19 * time.Second}) != phaseKey(Phase{Kind: PhaseIdleConfirming, Left: 3 * time.Second}) {
		t.Fatal("countdown duplicated phase")
	}
	if phaseKey(Phase{Kind: PhaseSubagents, Running: 2}) == phaseKey(Phase{Kind: PhaseSubagents, Running: 1, Done: 1}) {
		t.Fatal("subagent identity lost")
	}
	if !IsPhaseLine("📄 handoff file written") || IsPhaseLine("✓ step complete (handoff + idle turn)") {
		t.Fatal("decision evictable")
	}
}
func TestSourceCapEvictsOldestPhasesPreservesDecisions(t *testing.T) {
	logs := []string{"▶ agent_prompt started"}
	for i := range 300 {
		logs = append(logs, fmt.Sprintf("🧩 sub-agents: %d running · 0 done", i))
	}
	logs = append(logs, "⏸ agent idle — confirming completion (20s)", "⚠ handoff written but 3 tasks still pending — waiting (up to 15m)", "↻ retry 2/5 in 23s (provider overloaded: 529)", "✓ step complete (handoff + idle turn)")
	logs = CapNodeLogs(logs, 200)
	if len(logs) != 200 || logs[0] != "▶ agent_prompt started" || logs[len(logs)-1] != "✓ step complete (handoff + idle turn)" {
		t.Fatal(logs)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "↻") || !strings.Contains(joined, "⚠") || strings.Contains(joined, "🧩 sub-agents: 0 running · 0 done") || !strings.Contains(joined, "🧩 sub-agents: 299 running · 0 done") {
		t.Fatal(joined)
	}
	short := []string{}
	for i := range 10 {
		short = append(short, fmt.Sprintf("✓ %d", i))
	}
	if len(CapNodeLogs(short, 10)) != 10 {
		t.Fatal("below cap")
	}
}
func TestSourceCapCountsReplacedMarkersAndTinyCaps(t *testing.T) {
	logs := []string{}
	for i := range 1000 {
		logs = append(logs, fmt.Sprintf("✓ iteration %d", i))
	}
	logs = CapNodeLogs(logs, 200)
	if len(logs) != 200 || logs[0] != "✓ iteration 0" || logs[49] != "✓ iteration 49" || logs[50] != "… 801 lines elided (log cap) …" || logs[51] != "✓ iteration 851" || logs[199] != "✓ iteration 999" {
		t.Fatal(logs)
	}
	for i := 1000; i < 1500; i++ {
		logs = append(logs, fmt.Sprintf("✓ iteration %d", i))
		logs = CapNodeLogs(logs, 200)
		if len(logs) > 200 {
			t.Fatal(len(logs))
		}
	}
	marker, visible := 0, 0
	for _, line := range logs {
		if n, ok := elidedCount(line); ok {
			marker = n
		} else {
			visible++
		}
	}
	if marker+visible != 1500 || logs[len(logs)-1] != "✓ iteration 1499" {
		t.Fatal(marker, visible, logs[len(logs)-1])
	}
	tiny := []string{}
	for i := range 10 {
		tiny = append(tiny, fmt.Sprintf("✓ %d", i))
	}
	tiny = CapNodeLogs(tiny, 2)
	if len(tiny) != 2 || tiny[0] != "✓ 8" || tiny[1] != "✓ 9" {
		t.Fatal(tiny)
	}
	mixed := []string{}
	for i := range 300 {
		prefix := "⏳"
		if i%3 == 0 {
			prefix = "✓"
		}
		mixed = append(mixed, fmt.Sprintf("%s %d", prefix, i))
	}
	mixed = CapNodeLogs(mixed, 150)
	decisions := 0
	for _, l := range mixed {
		if strings.HasPrefix(l, "✓") {
			decisions++
		}
		if _, ok := elidedCount(l); ok {
			t.Fatal("phase eviction created marker")
		}
	}
	if len(mixed) != 150 || decisions != 100 {
		t.Fatal(len(mixed), decisions)
	}
}
func TestSourceCapLinearBound(t *testing.T) {
	logs := make([]string, 200000)
	for i := range logs {
		prefix := "✓"
		if i%2 == 0 {
			prefix = "⏳"
		}
		logs[i] = fmt.Sprintf("%s %d", prefix, i)
	}
	start := time.Now()
	logs = CapNodeLogs(logs, 200)
	if len(logs) != 200 || time.Since(start) >= 2*time.Second {
		t.Fatal(len(logs), time.Since(start))
	}
}
