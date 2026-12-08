package sessionmanager

import (
	"context"
	"math"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type agentProcRow struct {
	pid, ppid uint32
	cpu       uint64
}

func parseAgentCPUTime(text string) (uint64, bool) {
	days := uint64(0)
	rest := text
	if d, r, ok := strings.Cut(text, "-"); ok {
		n, e := strconv.ParseUint(d, 10, 64)
		if e != nil {
			return 0, false
		}
		days = n
		rest = r
	}
	parts := strings.Split(rest, ":")
	var h, m uint64
	var sec string
	var e error
	switch len(parts) {
	case 3:
		h, e = strconv.ParseUint(parts[0], 10, 64)
		if e != nil {
			return 0, false
		}
		m, e = strconv.ParseUint(parts[1], 10, 64)
		sec = parts[2]
	case 2:
		m, e = strconv.ParseUint(parts[0], 10, 64)
		sec = parts[1]
	default:
		return 0, false
	}
	if e != nil {
		return 0, false
	}
	seconds, e := strconv.ParseFloat(sec, 64)
	if e != nil {
		return 0, false
	}
	// Rust's float-to-u64 cast saturates and truncates, including NaN.
	ms := seconds * 1000
	var fraction uint64
	if ms >= float64(math.MaxUint64) {
		fraction = math.MaxUint64
	} else if ms > 0 && !math.IsNaN(ms) {
		fraction = uint64(ms)
	}
	return days*86400000 + h*3600000 + m*60000 + fraction, true
}
func agentProcessTable(ctx context.Context) []agentProcRow {
	flags := "-ax"
	if runtime.GOOS == "darwin" {
		flags = "-axS"
	}
	raw, e := exec.CommandContext(ctx, "ps", flags, "-o", "pid=,ppid=,time=").Output()
	if e != nil {
		return nil
	}
	rows := []agentProcRow{}
	for _, line := range strings.Split(string(raw), "\n") {
		p := strings.Fields(line)
		if len(p) < 3 {
			continue
		}
		pid, e := strconv.ParseUint(p[0], 10, 32)
		if e != nil {
			continue
		}
		parent, e := strconv.ParseUint(p[1], 10, 32)
		if e != nil {
			continue
		}
		cpu, ok := parseAgentCPUTime(p[2])
		if ok {
			rows = append(rows, agentProcRow{uint32(pid), uint32(parent), cpu})
		}
	}
	return rows
}
func descendantCPUMillis(root uint32, rows []agentProcRow) uint64 {
	children := map[uint32][]uint32{}
	cpu := map[uint32]uint64{}
	for _, r := range rows {
		children[r.ppid] = append(children[r.ppid], r.pid)
		cpu[r.pid] = r.cpu
	}
	seen := map[uint32]bool{}
	stack := append([]uint32{}, children[root]...)
	var total uint64
	for len(stack) > 0 {
		pid := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		total += cpu[pid]
		stack = append(stack, children[pid]...)
	}
	return total
}

// TreeActive samples descendants only: the agent's own TUI repaints do not
// establish work. Process sampling and the delay honor owner cancellation.
func (m *Manager) TreeActive(ctx context.Context, id string) bool {
	h := m.LiveHandle(id)
	if h == nil || ctx.Err() != nil || h.PID() <= 0 {
		return false
	}
	pid := uint32(h.PID())
	table, native := ownedAgentTurnTable(pid)
	if native {
		return sampleAgentTurnTree(ctx, h, table) == turnBusy && m.LiveHandle(id) == h
	}
	before := descendantCPUMillis(pid, agentProcessTable(ctx))
	timer := time.NewTimer(750 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
	}
	after := descendantCPUMillis(pid, agentProcessTable(ctx))
	return before <= math.MaxUint64-30 && after > before+30
}
