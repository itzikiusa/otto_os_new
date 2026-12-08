package websocket

import (
	"fmt"
	"time"
)

const (
	CreditWindowDefault uint64 = 1024 * 1024
	CreditWindowMin     uint64 = 64 * 1024
	CreditWindowMax     uint64 = 8 * 1024 * 1024
	FlowAutoResume             = 2 * time.Second
)

// CreditStep tells a terminal/room transport whether to send bytes, rebuild
// from one atomic snapshot, or wait. Snapshot payloads never consume credit.
type CreditStepKind uint8

const (
	CreditIdle CreditStepKind = iota
	CreditSend
	CreditResync
)

type CreditStep struct {
	Kind CreditStepKind
	Data []byte
}

// CreditGate is per viewer, never a PTY backpressure gate. A full client window
// plus one held window is bounded; more output becomes one owed snapshot.
type CreditGate struct {
	window, sent, acked uint64
	held                []byte
	skipped             bool
	stalledSince        *time.Time
	forgiven            bool
}

func NewCreditGate(requested uint64) *CreditGate {
	if requested == 0 {
		requested = CreditWindowDefault
	} else {
		requested = max(CreditWindowMin, min(requested, CreditWindowMax))
	}
	return &CreditGate{window: requested}
}
func (g *CreditGate) GrantFrame() string {
	return fmt.Sprintf(`{"type":"credit","window":%d}`, g.window)
}
func (g *CreditGate) unacked() uint64 { return g.sent - g.acked }
func (g *CreditGate) available() int {
	u := g.unacked()
	if u >= g.window {
		return 0
	}
	return int(g.window - u)
}
func (g *CreditGate) waiting() bool { return g.skipped || (len(g.held) > 0 && g.available() == 0) }
func (g *CreditGate) trackStall(now time.Time) {
	if !g.waiting() {
		g.stalledSince = nil
	} else if g.stalledSince == nil && !g.forgiven {
		copy := now
		g.stalledSince = &copy
	}
}
func (g *CreditGate) take() CreditStep {
	n := min(g.available(), len(g.held))
	if n == 0 {
		return CreditStep{Kind: CreditIdle}
	}
	g.sent += uint64(n)
	out := g.held[:n:n]
	g.held = g.held[n:]
	if len(g.held) == 0 {
		g.held = nil
	}
	return CreditStep{Kind: CreditSend, Data: out}
}

// Push transfers ownership of chunk to the result on the normal zero-copy path.
// The caller must not mutate that slice after handing it to the gate.
func (g *CreditGate) Push(chunk []byte, now time.Time) CreditStep {
	step := CreditStep{Kind: CreditIdle}
	if g.skipped {
	} else if len(g.held) == 0 && len(chunk) <= g.available() {
		g.sent += uint64(len(chunk))
		step = CreditStep{Kind: CreditSend, Data: chunk}
	} else {
		if uint64(len(chunk)) > g.window-uint64(len(g.held)) {
			g.held = nil
			g.skipped = true
		} else {
			g.held = append(g.held, chunk...)
			step = g.take()
		}
	}
	g.trackStall(now)
	return step
}
func (g *CreditGate) reopen() CreditStep {
	if g.skipped {
		if g.unacked() > g.window/4 {
			return CreditStep{Kind: CreditIdle}
		}
		g.skipped = false
		return CreditStep{Kind: CreditResync}
	}
	return g.take()
}
func (g *CreditGate) Ack(cumulative uint64, now time.Time) CreditStep {
	c := min(cumulative, g.sent)
	if c > g.acked {
		g.acked = c
		g.forgiven = false
		if g.waiting() {
			copy := now
			g.stalledSince = &copy
		}
	}
	step := g.reopen()
	g.trackStall(now)
	return step
}
func (g *CreditGate) SkipOnInput(user bool, now time.Time) {
	if user && len(g.held) > 0 {
		g.held = nil
		g.skipped = true
		g.trackStall(now)
	}
}
func (g *CreditGate) Superseded() {
	g.held = nil
	g.skipped = false
	g.stalledSince = nil
	g.forgiven = false
}
func (g *CreditGate) StallDeadline() *time.Time {
	if g.stalledSince == nil {
		return nil
	}
	at := g.stalledSince.Add(FlowAutoResume)
	return &at
}

// Forgive drops held output without changing truthful acknowledgement counters.
// Only real client progress may reopen the window or rearm the stall deadline.
func (g *CreditGate) Forgive() {
	g.held = nil
	g.skipped = true
	g.stalledSince = nil
	g.forgiven = true
}

type FlowGate struct{ pausedUntil *time.Time }

func (g *FlowGate) Pause(now time.Time) { at := now.Add(FlowAutoResume); g.pausedUntil = &at }
func (g *FlowGate) IsPaused() bool      { return g.pausedUntil != nil }
func (g *FlowGate) Resume() bool        { was := g.IsPaused(); g.pausedUntil = nil; return was }
func (g *FlowGate) Deadline() *time.Time {
	if g.pausedUntil == nil {
		return nil
	}
	copy := *g.pausedUntil
	return &copy
}
