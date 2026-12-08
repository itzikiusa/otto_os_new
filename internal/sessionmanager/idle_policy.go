package sessionmanager

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

type idleCPUPoint struct {
	handle *pty.Handle
	millis uint64
}
type idlePolicyState struct {
	mu  sync.Mutex
	cpu map[string]idleCPUPoint
}
type idleCandidate struct {
	id           string
	handle       *pty.Handle
	output, used time.Time
	row          sessionmodel.Session
}
type idleSweep struct {
	manager  *Manager
	now      time.Time
	table    func(context.Context) []agentProcRow
	rows     []agentProcRow
	sampled  bool
	verdicts map[*pty.Handle]bool
}

// Unsigned settings retain Rust Value::as_u64 semantics, including JSON numbers.
func idleUnsigned(value any) (uint64, bool) {
	switch v := value.(type) {
	case uint64:
		return v, true
	case uint:
		return uint64(v), true
	case uint32:
		return uint64(v), true
	case int:
		if v >= 0 {
			return uint64(v), true
		}
	case int64:
		if v >= 0 {
			return uint64(v), true
		}
	case json.Number:
		n, err := strconv.ParseUint(string(v), 10, 64)
		return n, err == nil
	case float64:
		if v >= 0 && v < 18446744073709551616.0 && math.Trunc(v) == v {
			return uint64(v), true
		}
	}
	return 0, false
}
func (m *Manager) idleSetting(ctx context.Context, key string, fallback uint64) uint64 {
	if m.options.Settings != nil {
		if value, err := m.options.Settings.Get(ctx, key); err == nil {
			if n, ok := idleUnsigned(value); ok {
				return n
			}
		}
	}
	return fallback
}
func idleElapsedAtLeast(now, at time.Time, seconds uint64) bool {
	// Compare in seconds without overflowing time.Duration on large user values.
	elapsed := now.Sub(at)
	return elapsed >= 0 && uint64(elapsed/time.Second) >= seconds
}
func idlePinned(row sessionmodel.Session) bool {
	var pin bool
	_ = json.Unmarshal(metadata(row.Meta)["keep_alive"], &pin)
	return pin
}
func idleFreshTurn(open *bool, age *time.Duration) bool {
	return open != nil && *open && age != nil && *age < ReapUnresumableGrace
}
func (s *idleSweep) turnHeld(ctx context.Context, row sessionmodel.Session) bool {
	var age *time.Duration
	path := s.manager.ActivityArtifact(ctx, row.ID)
	if path == nil {
		return false
	}
	if info, err := os.Stat(*path); err == nil {
		elapsed := s.now.Sub(info.ModTime())
		if elapsed >= 0 {
			age = &elapsed
		}
	}
	return idleFreshTurn(restartArtifactTurnOpen(row.Provider, *path), age)
}
func (s *idleSweep) cpuHeld(ctx context.Context, c idleCandidate) bool {
	if held, ok := s.verdicts[c.handle]; ok {
		return held
	}
	if !s.sampled {
		s.rows = s.table(ctx)
		s.sampled = true
	}
	current := descendantCPUMillis(uint32(c.handle.PID()), s.rows)
	previous, ok := s.manager.idlePolicy.cpu[c.id]
	held := (!ok || previous.handle != c.handle) && current > 0
	if ok && previous.handle == c.handle && current > previous.millis && current-previous.millis > 200 {
		held = true
	}
	s.manager.idlePolicy.cpu[c.id] = idleCPUPoint{c.handle, current}
	s.verdicts[c.handle] = held
	return held
}
func (m *Manager) idleCandidates() []idleCandidate {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]idleCandidate, 0, len(m.sessions))
	for id, slot := range m.sessions {
		if slot.handle != nil {
			at := slot.handle.LastOutputAt()
			out = append(out, idleCandidate{id: id, handle: slot.handle, output: at, used: maxTime(at, slot.touched)})
		}
	}
	return out
}
func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
func (m *Manager) idleResumable(row sessionmodel.Session) bool {
	return row.Kind == sessionmodel.Agent && row.ProviderSessionID != nil && m.providers != nil && m.providers.SupportsResume(row.Provider)
}

// SuspendIdleUnattached applies the source idle policy followed by its soft LRU
// live-agent cap. A single lazy process sample and verdict cache serve both
// passes, so the cap cannot erase a CPU hold established by the idle pass.
func (m *Manager) SuspendIdleUnattached(ctx context.Context) (int, error) {
	return m.suspendIdleAt(ctx, time.Now(), agentProcessTable)
}
func (m *Manager) suspendIdleAt(ctx context.Context, now time.Time, table func(context.Context) []agentProcRow) (int, error) {
	m.idlePolicy.mu.Lock()
	defer m.idlePolicy.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if m.shuttingDown.Load() {
		return 0, nil
	}
	grace := m.idleSetting(ctx, "idle_suspend_grace_secs", uint64(SuspendGrace/time.Second))
	manual := m.idleSetting(ctx, "manual_idle_suspend_secs", uint64(ManualIdleSuspend/time.Second))
	cap := m.idleSetting(ctx, "max_live_agent_sessions", MaxLiveAgentSessions)
	candidates := m.idleCandidates()
	if m.idlePolicy.cpu == nil {
		m.idlePolicy.cpu = make(map[string]idleCPUPoint)
	}
	live := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		live[c.id] = true
	}
	for id := range m.idlePolicy.cpu {
		if !live[id] {
			delete(m.idlePolicy.cpu, id)
		}
	}
	sweep := idleSweep{manager: m, now: now, table: table, verdicts: make(map[*pty.Handle]bool)}
	freed := 0
	retire := func(c idleCandidate, seconds uint64, reason string, kill bool) {
		changed, err := m.retireIdle(ctx, c, now, seconds, reason, kill)
		if err != nil {
			slog.WarnContext(ctx, "idle session reclamation failed", "session", c.id, "error", err)
		} else if changed {
			freed++
			delete(m.idlePolicy.cpu, c.id)
		}
	}
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return freed, err
		}
		if !idleElapsedAtLeast(now, c.output, grace) || m.IsWatched(c.id) {
			continue
		}
		if sweep.cpuHeld(ctx, c) {
			continue
		}
		row, err := m.repo.Get(ctx, c.id)
		if err != nil {
			continue
		}
		c.row = row
		if idlePinned(row) {
			continue
		}
		if IsUserStarted(row) && !m.IsPassiveResume(c.id) && (manual == 0 || !idleElapsedAtLeast(now, c.output, manual)) {
			continue
		}
		if sweep.turnHeld(ctx, row) {
			continue
		}
		if m.idleResumable(row) {
			retire(c, grace, "idle", false)
		} else if row.Kind == sessionmodel.Agent && !row.IsForegroundAgent() && idleElapsedAtLeast(now, c.output, uint64(ReapUnresumableGrace/time.Second)) {
			retire(c, uint64(ReapUnresumableGrace/time.Second), "", true)
		}
	}
	if cap == 0 {
		return freed, ctx.Err()
	}
	agents := []idleCandidate{}
	for _, c := range m.idleCandidates() {
		if err := ctx.Err(); err != nil {
			return freed, err
		}
		row, err := m.repo.Get(ctx, c.id)
		if err == nil && row.Kind == sessionmodel.Agent && row.Provider != "shell" {
			c.row = row
			agents = append(agents, c)
		}
	}
	if uint64(len(agents)) <= cap {
		return freed, ctx.Err()
	}
	excess := uint64(len(agents)) - cap
	sort.Slice(agents, func(i, j int) bool {
		if agents[i].used.Equal(agents[j].used) {
			return agents[i].id < agents[j].id
		}
		return agents[i].used.Before(agents[j].used)
	})
	quiet := min(grace, uint64(CapMinQuiet/time.Second))
	for _, c := range agents {
		if excess == 0 {
			break
		}
		if err := ctx.Err(); err != nil {
			return freed, err
		}
		if !idleElapsedAtLeast(now, c.output, quiet) || m.IsWatched(c.id) || !m.idleResumable(c.row) || idlePinned(c.row) || c.row.Status == sessionmodel.Working {
			continue
		}
		if sweep.cpuHeld(ctx, c) || sweep.turnHeld(ctx, c.row) {
			continue
		}
		before := freed
		retire(c, quiet, "cap", false)
		if freed > before {
			excess--
		}
	}
	return freed, ctx.Err()
}

// The slow policy reads run before acquiring lifecycle authority. Recheck the
// generation, viewer, engine turn and quiet clock atomically with detachment;
// a replacement process or newly acquired work/view hold always wins.
func (m *Manager) retireIdle(ctx context.Context, c idleCandidate, now time.Time, seconds uint64, reason string, kill bool) (bool, error) {
	slot := m.inputSlot(c.id)
	if err := slot.lifecycle.lockContext(ctx); err != nil {
		return false, err
	}
	defer slot.lifecycle.Unlock()
	row, err := m.repo.Get(ctx, c.id)
	if err != nil {
		return false, err
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	m.mu.Lock()
	watched := len(slot.conns) > 0 || slot.turns > 0 || !slot.viewed.IsZero() && now.Sub(slot.viewed) < ViewHold
	valid := !m.shuttingDown.Load() && slot.handle == c.handle && !watched && idleElapsedAtLeast(now, c.handle.LastOutputAt(), seconds)
	if !valid {
		m.mu.Unlock()
		return false, nil
	}
	// Pinning and resume identity may have changed while transcript IO ran.
	if idlePinned(row) || !kill && !m.idleResumable(row) || kill && (row.Kind != sessionmodel.Agent || row.IsForegroundAgent()) {
		m.mu.Unlock()
		return false, nil
	}
	if reason == "cap" && row.Status == sessionmodel.Working {
		m.mu.Unlock()
		return false, nil
	}
	if kill {
		if err = c.handle.Kill(); err != nil {
			m.mu.Unlock()
			return false, err
		}
	}
	slot.handle = nil
	slot.passive = false
	slot.viewed = time.Time{}
	m.publishGridLocked(slot)
	m.mu.Unlock()
	if !kill {
		_ = c.handle.Kill()
	}
	slot.retiring = retireExit(c.handle)
	// Detachment committed the retirement. Owner cancellation may stop later
	// sweeps, but must not abandon credential cleanup or its durable state.
	// Maintenance shutdown joins this settlement before releasing storage.
	settlement := context.WithoutCancel(ctx)
	m.networksRuntime().Clear(c.id)
	m.retireCredentials(settlement, row)
	status := sessionmodel.Reconnectable
	if kill {
		status = sessionmodel.Exited
	}
	if err = m.repo.UpdateStatus(settlement, c.id, status); err != nil {
		return true, err
	}
	m.publish(events.SessionStatus{SessionID: c.id, WorkspaceID: row.WorkspaceID, Status: status})
	if kill {
		m.recordLifecycle(row, "Killed")
	} else {
		line := "Suspended (idle — freed memory, still resumable)"
		if reason == "cap" {
			line = "Suspended (live-session cap — freed memory, still resumable)"
		}
		m.recordLifecycle(row, line)
		m.stampSuspended(settlement, row, reason, nil)
	}
	return true, nil
}
