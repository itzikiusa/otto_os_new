package agentrun

import (
	"fmt"
	"strconv"
	"strings"
)

func PhaseLine(p Phase, provider string) string {
	switch p.Kind {
	case PhaseBooting:
		return "⏳ starting " + provider + " session"
	case PhasePromptAccepted:
		return "✉ prompt accepted"
	case PhaseWorking:
		return "⚙ working"
	case PhaseSubagents:
		return fmt.Sprintf("🧩 sub-agents: %d running · %d done", p.Running, p.Done)
	case PhaseIdleConfirming:
		return "⏸ agent idle — confirming completion (20s)"
	case PhaseHandoffWrittenWaiting:
		if p.Pending == 0 {
			return "📄 handoff written — waiting for the turn to end (up to 15m)"
		}
		return fmt.Sprintf("⚠ handoff written but %d tasks still pending — waiting (up to 15m)", p.Pending)
	case PhaseHandoffMissingGrace:
		return "⏸ handoff file missing — waiting up to 90s for the agent's final reply"
	case PhaseBashLinger:
		return "⏸ background task still running — waiting up to 15m"
	default:
		return ""
	}
}
func IsPhaseLine(line string) bool {
	for _, prefix := range []string{"⏳", "✉", "⚙", "🧩", "⏸", "📄"} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}
func elidedCount(line string) (int, bool) {
	const prefix = "… "
	const suffix = " lines elided (log cap) …"
	if !strings.HasPrefix(line, prefix) || !strings.HasSuffix(line, suffix) {
		return 0, false
	}
	n, e := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(line, prefix), suffix), 10, strconv.IntSize)
	return int(n), e == nil
}

// CapNodeLogs is linear: drop oldest phase chatter first, then count the
// collapsed middle while preserving the initial quarter and newest decisions.
func CapNodeLogs(logs []string, cap int) []string {
	if cap < 0 {
		cap = 0
	}
	if len(logs) <= cap {
		return logs
	}
	phases := 0
	for _, l := range logs {
		if IsPhaseLine(l) {
			phases++
		}
	}
	evict := min(len(logs)-cap, phases)
	if evict > 0 {
		kept := logs[:0]
		for _, l := range logs {
			if evict > 0 && IsPhaseLine(l) {
				evict--
				continue
			}
			kept = append(kept, l)
		}
		logs = kept
	}
	if len(logs) <= cap {
		return logs
	}
	if cap < 3 {
		return logs[len(logs)-cap:]
	}
	head := max(cap/4, 1)
	tail := cap - 1 - head
	end := len(logs) - tail
	elided := 0
	for _, l := range logs[head:end] {
		if n, ok := elidedCount(l); ok {
			elided += n
		} else {
			elided++
		}
	}
	marker := fmt.Sprintf("… %d lines elided (log cap) …", elided)
	logs[head] = marker
	copy(logs[head+1:], logs[end:])
	return logs[:cap]
}
