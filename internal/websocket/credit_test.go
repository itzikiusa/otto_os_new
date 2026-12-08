package websocket

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"
	"time"
)

func requireStep(t *testing.T, s CreditStep, kind CreditStepKind, n int) {
	t.Helper()
	if s.Kind != kind || len(s.Data) != n {
		t.Fatalf("step %+v expected kind %d len %d", s, kind, n)
	}
}
func TestCreditSourceGrantClampAndNormalOutput(t *testing.T) {
	for _, tt := range []struct{ requested, want uint64 }{{0, 1024 * 1024}, {1, 64 * 1024}, {math.MaxUint64, 8 * 1024 * 1024}} {
		g := NewCreditGate(tt.requested)
		var o struct {
			Type   string
			Window uint64
		}
		if e := json.Unmarshal([]byte(g.GrantFrame()), &o); e != nil || o.Type != "credit" || o.Window != tt.want {
			t.Fatal(o, e)
		}
	}
	g := NewCreditGate(1024 * 1024)
	now := time.Now()
	acked := uint64(0)
	for i := 0; i < 10000; i++ {
		chunk := []byte("line\r\n")
		s := g.Push(chunk, now)
		if s.Kind != CreditSend || !bytes.Equal(s.Data, chunk) {
			t.Fatal(s)
		}
		acked += uint64(len(chunk))
		if i%100 == 0 {
			requireStep(t, g.Ack(acked, now), CreditIdle, 0)
		}
	}
	if g.waiting() || g.StallDeadline() != nil {
		t.Fatal("normal stream stalled")
	}
}
func TestCreditSourceBurstLosslessBounded(t *testing.T) {
	now := time.Now()
	for _, burst := range []int{1, 2, 8, 64} {
		g := NewCreditGate(1024 * 1024)
		var produced, delivered []byte
		var backlog, consumed uint64
		seq := byte(0)
		for len(produced) < 2*1024*1024 {
			for i := 0; i < burst && len(produced) < 2*1024*1024; i++ {
				chunk := make([]byte, 64*1024)
				for j := range chunk {
					chunk[j] = seq + byte(j)
				}
				seq++
				produced = append(produced, chunk...)
				s := g.Push(chunk, now)
				if s.Kind == CreditSend {
					backlog += uint64(len(s.Data))
					delivered = append(delivered, s.Data...)
				}
				if g.unacked() > g.window {
					t.Fatal("window exceeded")
				}
			}
			parsed := min(backlog, uint64(64*1024))
			backlog -= parsed
			consumed += parsed
			s := g.Ack(consumed, now)
			if s.Kind == CreditSend {
				backlog += uint64(len(s.Data))
				delivered = append(delivered, s.Data...)
			}
		}
		for backlog > 0 || len(g.held) > 0 {
			consumed += backlog
			backlog = 0
			s := g.Ack(consumed, now)
			if s.Kind == CreditResync {
				t.Fatal("two-window burst skipped")
			}
			if s.Kind == CreditSend {
				backlog += uint64(len(s.Data))
				delivered = append(delivered, s.Data...)
			}
		}
		if !bytes.Equal(produced, delivered) {
			t.Fatalf("burst %d changed order/output", burst)
		}
	}
}
func TestCreditSourceOverflowOneSnapshotAtQuarter(t *testing.T) {
	now := time.Now()
	g := NewCreditGate(1024 * 1024)
	for i := 0; i < 16; i++ {
		requireStep(t, g.Push(make([]byte, 64*1024), now), CreditSend, 64*1024)
	}
	for i := 0; i < 16; i++ {
		requireStep(t, g.Push(make([]byte, 64*1024), now), CreditIdle, 0)
	}
	if len(g.held) != 1024*1024 || g.skipped {
		t.Fatal("one held window lost")
	}
	g.Push([]byte{1}, now)
	if !g.skipped || len(g.held) != 0 {
		t.Fatal("overflow not discarded")
	}
	for i := 0; i < 100; i++ {
		requireStep(t, g.Push(make([]byte, 64*1024), now), CreditIdle, 0)
	}
	requireStep(t, g.Ack(512*1024, now), CreditIdle, 0)
	requireStep(t, g.Ack(768*1024, now), CreditResync, 0)
	requireStep(t, g.Ack(1024*1024, now), CreditIdle, 0)
	requireStep(t, g.Push([]byte("live"), now), CreditSend, 4)
}
func TestCreditSourceInputAndSnapshotSupersession(t *testing.T) {
	now := time.Now()
	for _, user := range []bool{false, true} {
		g := NewCreditGate(64 * 1024)
		g.Push(make([]byte, 64*1024), now)
		g.Push([]byte("held"), now)
		g.SkipOnInput(user, now)
		if user {
			if !g.skipped || len(g.held) != 0 {
				t.Fatal("real typing kept stale output")
			}
			g.Superseded()
			requireStep(t, g.Ack(64*1024, now), CreditIdle, 0)
		} else {
			requireStep(t, g.Ack(64*1024, now), CreditSend, 4)
		}
	}
	g := NewCreditGate(64 * 1024)
	g.Push(make([]byte, 64*1024), now)
	g.Push([]byte("held"), now)
	g.Superseded()
	if len(g.held) != 0 || g.skipped || g.StallDeadline() != nil {
		t.Fatal("snapshot failed supersession")
	}
	requireStep(t, g.Ack(64*1024, now), CreditIdle, 0)
}
func TestCreditSourceAckClampStallAndRepeatedStalls(t *testing.T) {
	now := time.Now()
	g := NewCreditGate(64 * 1024)
	g.Push(make([]byte, 64*1024), now)
	if g.StallDeadline() != nil {
		t.Fatal("full without waiting armed stall")
	}
	g.Push(make([]byte, 10), now)
	if at := g.StallDeadline(); at == nil || !at.Equal(now.Add(2*time.Second)) {
		t.Fatal(at)
	}
	t1 := now.Add(1500 * time.Millisecond)
	requireStep(t, g.Ack(1024, t1), CreditSend, 10)
	if g.StallDeadline() != nil {
		t.Fatal("no held bytes but stalled")
	}
	requireStep(t, g.Push(make([]byte, 2048), t1), CreditSend, 1014)
	before := g.unacked()
	g.Forgive()
	if g.unacked() != before || len(g.held) != 0 || !g.skipped || g.StallDeadline() != nil {
		t.Fatal("forgiveness reopened credit")
	}
	for i := 0; i < 50; i++ {
		requireStep(t, g.Push(make([]byte, 4096), t1), CreditIdle, 0)
	}
	requireStep(t, g.Ack(g.sent-32768, t1), CreditIdle, 0)
	requireStep(t, g.Ack(g.sent-1000, t1), CreditResync, 0)
	requireStep(t, g.Ack(math.MaxUint64, t1), CreditIdle, 0)
	if g.acked != g.sent {
		t.Fatal("future ack not clamped")
	}
	acked := g.acked
	g.Ack(5, t1)
	if g.acked != acked {
		t.Fatal("stale ack regressed")
	}
	h := NewCreditGate(256 * 1024)
	var backlog, consumed uint64
	for cycle := 0; cycle < 20; cycle++ {
		for i := 0; i < 40; i++ {
			s := h.Push(make([]byte, 16*1024), now)
			if s.Kind == CreditSend {
				backlog += uint64(len(s.Data))
			}
			if h.unacked() > h.window {
				t.Fatal("window exceeded")
			}
		}
		if at := h.StallDeadline(); at != nil {
			now = *at
			h.Forgive()
		}
		if backlog > h.window {
			t.Fatal("repeated stalls flooded client")
		}
		if cycle%2 == 1 {
			consumed += backlog
			backlog = 0
			s := h.Ack(consumed, now)
			if s.Kind == CreditSend {
				backlog += uint64(len(s.Data))
			}
			if s.Kind == CreditResync {
				h.Superseded()
			}
		}
	}
}
func TestFlowPauseRearmsAndResumeReportsState(t *testing.T) {
	var gate FlowGate
	now := time.Now()
	if gate.IsPaused() || gate.Resume() {
		t.Fatal("new gate paused")
	}
	gate.Pause(now)
	gate.Pause(now.Add(time.Second))
	if !gate.IsPaused() || !gate.Deadline().Equal(now.Add(3*time.Second)) {
		t.Fatal("pause did not rearm")
	}
	if !gate.Resume() || gate.Resume() || gate.Deadline() != nil {
		t.Fatal("resume state wrong")
	}
}
