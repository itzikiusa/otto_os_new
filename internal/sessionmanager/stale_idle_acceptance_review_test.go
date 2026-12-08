package sessionmanager

// Tests-first acceptance: original Rust monitor consumes the one delayed
// confirmation when it is busy, rather than treating every later idle tick as
// another completion candidate. No production changes in this packet.
import (
	"context"
	"strings"
	"testing"
	"time"

	"otto/internal/pty"
)

func TestAcceptancePTYAttentionBusyOrUnknownDoesNotRaiseOldIdle(t *testing.T) {
	for _, verdict := range []struct {
		name  string
		value turnProbeResult
	}{
		{"known-busy", turnBusy}, {"unknown", turnUnknown},
	} {
		t.Run(verdict.name, func(t *testing.T) {
			for _, delay := range []struct {
				name  string
				value time.Duration
			}{
				{"47-seconds", 47 * time.Second}, {"21-minutes", 21 * time.Minute},
			} {
				t.Run(delay.name, func(t *testing.T) {
					m, row, h, slot, watch, sub := turnFixture(t, true)
					ctx := context.Background()
					// The first candidate is a real private PTY response to accepted input,
					// not elapsed silence or merely the synthetic shell's startup output.
					before := h.OutputRevision()
					if err := m.Input(ctx, row.ID, []byte("first-acceptance-turn\n")); err != nil {
						t.Fatal(err)
					}
					eventually(t, "first actual PTY reply", func() bool {
						for _, line := range h.ScreenRows() {
							if strings.Contains(line, "reply:first-acceptance-turn") {
								return h.OutputRevision() > before
							}
						}
						return false
					})
					idle := armTurn(m, row, h, slot, watch)
					m.statusTick(ctx, row, h, slot, watch, idle.Add(44*time.Second))
					if n := turnCount(t, sub); n != 0 {
						t.Fatal("attention before original45s confirmation", n)
					}
					attempts := 0
					m.options.turnProbe = func(context.Context, *pty.Handle) turnProbeResult { attempts++; return verdict.value }
					m.statusTick(ctx, row, h, slot, watch, idle.Add(45*time.Second))
					if attempts != 1 {
						t.Fatal("test never exercised actual matured busy/unknown confirmation", attempts)
					}
					if n := turnCount(t, sub); n != 0 {
						t.Fatal("busy/unknown evidence invented a completed turn", n)
					}
					unchangedRevision, unchangedOutput := h.OutputRevision(), h.LastOutputAt()
					// Only the clock and later probe result change. No input, output,
					// resumption, replacement or new status boundary has occurred.
					m.options.turnProbe = func(context.Context, *pty.Handle) turnProbeResult { return turnQuiet }
					m.statusTick(ctx, row, h, slot, watch, idle.Add(delay.value))
					if h.OutputRevision() != unchangedRevision || !h.LastOutputAt().Equal(unchangedOutput) {
						t.Fatal("negative fixture produced fresh output")
					}
					if n := turnCount(t, sub); n != 0 {
						t.Errorf("old idle raised attention after %s with no new turn/output/status boundary: %d", delay.name, n)
					}
					// Required positive control: expiry of the old candidate must not suppress
					// a subsequent genuine turn. Exercise actual input/output and the same
					// production45s confirmation; no fake event bus publish or wall sleep.
					before = h.OutputRevision()
					if err := m.Input(ctx, row.ID, []byte("second-acceptance-turn\n")); err != nil {
						t.Fatal(err)
					}
					eventually(t, "second actual PTY reply", func() bool {
						for _, line := range h.ScreenRows() {
							if strings.Contains(line, "reply:second-acceptance-turn") {
								return h.OutputRevision() > before
							}
						}
						return false
					})
					next := armTurn(m, row, h, slot, watch)
					m.statusTick(ctx, row, h, slot, watch, next.Add(44*time.Second))
					if n := turnCount(t, sub); n != 0 {
						t.Fatal("fresh turn inherited old confirmation deadline", n)
					}
					m.statusTick(ctx, row, h, slot, watch, next.Add(45*time.Second))
					if n := turnCount(t, sub); n != 1 {
						t.Fatal("genuine new confirmed turn did not publish exactly once", n)
					}
					m.statusTick(ctx, row, h, slot, watch, next.Add(21*time.Minute))
					if n := turnCount(t, sub); n != 0 {
						t.Fatal("completed fresh turn repeated from elapsed idle", n)
					}
				})
			}
		})
	}
}
