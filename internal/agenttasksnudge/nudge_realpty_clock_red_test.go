//go:build (darwin || linux) && cgo

package agenttasksnudge

import (
	"context"
	"otto/internal/pty"
	"strings"
	"sync"
	"testing"
	"time"
)

type nudgeReadinessOwnedClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *nudgeReadinessOwnedClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.at }
func (c *nudgeReadinessOwnedClock) advance(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}
func nudgeReadinessClockFixture(t *testing.T) (*pty.Handle, *nudgeReadinessOwnedClock) {
	t.Helper()
	// A distinct epoch makes mixing wall time and instance time fail regardless
	// of CPU contention; no wall-clock sleep creates a passing readiness gate.
	clock := &nudgeReadinessOwnedClock{at: time.Date(2040, 1, 1, 0, 0, 0, 0, time.UTC)}
	dir := t.TempDir()
	h, err := pty.SpawnSized(pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `stty -echo; printf 'READY'; while IFS= read -r line; do printf 'ACK:%s' "$line"; done`}, CWD: &dir, NowSource: clock.now}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		h.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		if _, err := h.Wait(ctx); err != nil {
			t.Error("original real PTY did not join", err)
		}
	})
	waitUntil(t, "actual PTY readiness output", func() bool { return strings.Contains(string(h.ScreenSnapshot()), "READY") })
	if h.PID() <= 0 || h.HasExited() || len(h.Scrollback(1)) == 0 || h.Uptime() != 0 {
		t.Fatal("real live PTY/clock preconditions missing")
	}
	return h, clock
}
func TestNudgeRealPTYReadinessUsesOneClockAtExactUptimeFloor(t *testing.T) {
	h, clock := nudgeReadinessClockFixture(t)
	if tuiReady(h) {
		t.Fatal("young real PTY admitted")
	}
	clock.advance(UptimeFloor - time.Millisecond)
	if tuiReady(h) {
		t.Fatal("real PTY admitted below exact uptime floor")
	}
	clock.advance(time.Millisecond)
	if h.Uptime() != UptimeFloor || clock.now().Sub(h.LastOutputAt()) < TUISettle {
		t.Fatal("actual instance-clock floor/quiet preconditions not reached")
	}
	if !tuiReady(h) {
		t.Fatal("actual PTY reached logical uptime/quiet gates but readiness still uses wall time")
	}
}
func TestNudgeRealPTYOutputResetsLogicalSettleWithoutChangingProcess(t *testing.T) {
	h, clock := nudgeReadinessClockFixture(t)
	clock.advance(UptimeFloor)
	before := h.OutputRevision()
	if err := h.WriteAsync(context.Background(), []byte("fresh-output\n"), time.Second); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "actual fresh PTY output", func() bool {
		return h.OutputRevision() > before && strings.Contains(string(h.ScreenSnapshot()), "ACK:fresh-output")
	})
	if h.LastOutputAt() != clock.now() {
		t.Fatal("actual new bytes were not stamped by the original instance clock")
	}
	if tuiReady(h) {
		t.Fatal("fresh output did not reset settle gate")
	}
	clock.advance(TUISettle - time.Millisecond)
	if tuiReady(h) {
		t.Fatal("real PTY admitted below exact output settle boundary")
	}
	clock.advance(time.Millisecond)
	if h.HasExited() || clock.now().Sub(h.LastOutputAt()) != TUISettle {
		t.Fatal("live process/exact settle preconditions not met")
	}
	if !tuiReady(h) {
		t.Fatal("actual PTY reached exact logical settle boundary but readiness still uses wall time")
	}
}
