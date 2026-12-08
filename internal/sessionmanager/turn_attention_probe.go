package sessionmanager

import (
	"context"
	"errors"
	"math"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"otto/internal/pty"
)

type turnProbeResult uint8

const (
	turnUnknown turnProbeResult = iota
	turnQuiet
	turnBusy
)

// This checked scanner is separate from TreeActive's legacy bool API: missing
// or malformed process evidence must never become a known-quiet completion.
func turnProcessTable(ctx context.Context) ([]agentProcRow, error) {
	flags := "-ax"
	if runtime.GOOS == "darwin" {
		flags = "-axS"
	}
	raw, err := exec.CommandContext(ctx, "ps", flags, "-o", "pid=,ppid=,time=").Output()
	if err != nil {
		return nil, err
	}
	return parseTurnProcessTable(string(raw))
}
func parseTurnProcessTable(raw string) ([]agentProcRow, error) {
	rows := []agentProcRow{}
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 3 {
			return nil, errors.New("malformed process sample")
		}
		pid, err := strconv.ParseUint(fields[0], 10, 32)
		if err != nil || pid == 0 {
			return nil, errors.New("invalid process id")
		}
		parent, err := strconv.ParseUint(fields[1], 10, 32)
		if err != nil {
			return nil, err
		}
		cpu, ok := turnCPUTime(fields[2])
		if !ok {
			return nil, errors.New("invalid process cpu time")
		}
		rows = append(rows, agentProcRow{pid: uint32(pid), ppid: uint32(parent), cpu: cpu})
	}
	return rows, nil
}
func turnCPUTime(text string) (uint64, bool) {
	var total uint64
	add := func(text string, scale uint64) bool {
		value, err := strconv.ParseUint(text, 10, 64)
		if err != nil || value > (math.MaxUint64-total)/scale {
			return false
		}
		total += value * scale
		return true
	}
	if days, rest, found := strings.Cut(text, "-"); found {
		if !add(days, 86400000) {
			return 0, false
		}
		text = rest
	}
	parts := strings.Split(text, ":")
	if len(parts) != 2 && len(parts) != 3 {
		return 0, false
	}
	if len(parts) == 3 {
		if !add(parts[0], 3600000) {
			return 0, false
		}
		parts = parts[1:]
	}
	if !add(parts[0], 60000) {
		return 0, false
	}
	seconds, fraction, hasFraction := strings.Cut(parts[1], ".")
	if !add(seconds, 1000) {
		return 0, false
	}
	if hasFraction {
		if fraction == "" {
			return 0, false
		}
		for _, c := range fraction {
			if c < '0' || c > '9' {
				return 0, false
			}
		}
		fraction = (fraction + "000")[:3]
		if !add(fraction, 1) {
			return 0, false
		}
	}
	return total, true
}
func turnDescendantCPU(root uint32, rows []agentProcRow) (uint64, bool) {
	present := false
	children := map[uint32][]agentProcRow{}
	for _, row := range rows {
		if row.pid == root {
			present = true
		}
		children[row.ppid] = append(children[row.ppid], row)
	}
	if !present {
		return 0, false
	}
	seen := map[uint32]bool{root: true}
	stack := append([]agentProcRow(nil), children[root]...)
	var total uint64
	for len(stack) > 0 {
		row := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[row.pid] {
			return 0, false
		}
		seen[row.pid] = true
		if row.cpu > math.MaxUint64-total {
			return 0, false
		}
		total += row.cpu
		stack = append(stack, children[row.pid]...)
	}
	return total, true
}
func sampleTurnTree(ctx context.Context, h *pty.Handle, table func(context.Context) ([]agentProcRow, error), wait func(context.Context) error) turnProbeResult {
	if ctx.Err() != nil || h == nil || h.PID() <= 0 || h.HasExited() {
		return turnUnknown
	}
	rows, err := table(ctx)
	if err != nil {
		return turnUnknown
	}
	before, ok := turnDescendantCPU(uint32(h.PID()), rows)
	if !ok || wait(ctx) != nil {
		return turnUnknown
	}
	rows, err = table(ctx)
	if err != nil || ctx.Err() != nil || h.HasExited() {
		return turnUnknown
	}
	after, ok := turnDescendantCPU(uint32(h.PID()), rows)
	if !ok || after < before {
		return turnUnknown
	}
	if after-before > 30 {
		return turnBusy
	}
	return turnQuiet
}
func probeTurnTree(ctx context.Context, h *pty.Handle) turnProbeResult {
	if h == nil || h.PID() <= 0 {
		return turnUnknown
	}
	table, _ := ownedAgentTurnTable(uint32(h.PID()))
	return sampleAgentTurnTree(ctx, h, table)
}

func sampleAgentTurnTree(ctx context.Context, h *pty.Handle, table func(context.Context) ([]agentProcRow, error)) turnProbeResult {
	return sampleTurnTree(ctx, h, table, func(ctx context.Context) error {
		timer := time.NewTimer(750 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	})
}
