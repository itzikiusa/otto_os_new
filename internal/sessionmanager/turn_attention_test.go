package sessionmanager

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"testing"
	"time"

	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

// The fixture launches only an explicit shell under private HOME/SQLite.
func turnFixture(t *testing.T, echo bool) (*Manager, sessionmodel.Session, *pty.Handle, *sessionState, *statusWatch, *events.Subscription) {
	t.Helper()
	m, repo, sub, ws := fixture(t)
	m.options.statusTickSource = make(chan time.Time)
	m.options.turnProbe = func(context.Context, *pty.Handle) turnProbeResult { return turnQuiet }
	script := "stty -echo; printf 'turn-ready\\n'; while IFS= read -r line; do :; done"
	if echo {
		script = "stty -echo; printf 'turn-ready\\n'; while IFS= read -r line; do printf 'reply:%s\\n' \"$line\"; done"
	}
	row := shell(t, m, ws, script)
	h := m.LiveHandle(row.ID)
	eventually(t, "initial actual output", func() bool { return h.OutputRevision() > 0 })
	if err := repo.Pool().WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE sessions SET kind=?,provider=? WHERE id=?", sessionmodel.Agent, "fixture-agent", row.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	row.Kind, row.Provider = sessionmodel.Agent, "fixture-agent"
	return m, row, h, m.slot(row.ID), newStatusWatch(h, false), sub
}
func turnCount(t *testing.T, sub *events.Subscription) int {
	t.Helper()
	count := 0
	for {
		e, err := sub.TryRecv()
		if errors.Is(err, events.ErrEmpty) {
			return count
		}
		if err != nil {
			t.Fatal(err)
		}
		if a, ok := e.(events.SessionAttention); ok && a.Reason == "turn_end" {
			count++
		}
	}
}
func armTurn(m *Manager, row sessionmodel.Session, h *pty.Handle, slot *sessionState, watch *statusWatch) time.Time {
	output := h.LastOutputAt()
	m.statusTick(context.Background(), row, h, slot, watch, output)
	idle := output.Add(workingWindow)
	m.statusTick(context.Background(), row, h, slot, watch, idle)
	return idle
}
func TestTurnAttentionConfirmedOnceAndFreshBoundaryAfterRejectedProbe(t *testing.T) {
	m, row, h, slot, watch, sub := turnFixture(t, true)
	idle := armTurn(m, row, h, slot, watch)
	m.statusTick(context.Background(), row, h, slot, watch, idle.Add(44*time.Second))
	if n := turnCount(t, sub); n != 0 {
		t.Fatal("early", n)
	}
	verdict := turnUnknown
	m.options.turnProbe = func(context.Context, *pty.Handle) turnProbeResult { return verdict }
	for _, result := range []turnProbeResult{turnUnknown, turnBusy, turnUnknown} {
		verdict = result
		m.statusTick(context.Background(), row, h, slot, watch, idle.Add(45*time.Second))
		if n := turnCount(t, sub); n != 0 {
			t.Fatal("unknown/busy invented completion", n)
		}
	}
	verdict = turnQuiet
	m.statusTick(context.Background(), row, h, slot, watch, idle.Add(47*time.Second))
	if n := turnCount(t, sub); n != 0 {
		t.Fatal("rejected old idle became attention without a fresh turn", n)
	}
	m.statusTick(context.Background(), row, h, slot, watch, idle.Add(21*time.Minute))
	if n := turnCount(t, sub); n != 0 {
		t.Fatal("elapsed idle repeated completion", n)
	}
	// Preserve the genuine-completion positive after correcting the rewrite-only
	// retry expectation: new actual input/output creates a new turn boundary.
	before := h.OutputRevision()
	if err := m.Input(context.Background(), row.ID, []byte("fresh-boundary\n")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "actual fresh-boundary reply", func() bool {
		for _, line := range h.ScreenRows() {
			if line == "reply:fresh-boundary" {
				return h.OutputRevision() > before
			}
		}
		return false
	})
	next := armTurn(m, row, h, slot, watch)
	m.statusTick(context.Background(), row, h, slot, watch, next.Add(44*time.Second))
	if n := turnCount(t, sub); n != 0 {
		t.Fatal("fresh turn inherited old deadline", n)
	}
	m.statusTick(context.Background(), row, h, slot, watch, next.Add(45*time.Second))
	if n := turnCount(t, sub); n != 1 {
		t.Fatal("quiet completion of genuine fresh turn", n)
	}
	m.statusTick(context.Background(), row, h, slot, watch, next.Add(21*time.Minute))
	if n := turnCount(t, sub); n != 0 {
		t.Fatal("fresh completion repeated from elapsed idle", n)
	}
}

func TestTurnAttentionInputWithoutOutputCancelsPending(t *testing.T) {
	m, row, h, slot, watch, sub := turnFixture(t, false)
	idle := armTurn(m, row, h, slot, watch)
	before := h.OutputRevision()
	if err := m.Input(context.Background(), row.ID, []byte("next\n")); err != nil {
		t.Fatal(err)
	}
	m.statusTick(context.Background(), row, h, slot, watch, idle.Add(21*time.Minute))
	if n := turnCount(t, sub); n != 0 {
		t.Fatal("input reused preceding turn", n)
	}
	if h.OutputRevision() != before {
		t.Fatal("fixture echoed input; negative case was not output-free")
	}
}
func TestTurnAttentionOutputDuringProbeRequiresNewConfirmation(t *testing.T) {
	m, row, h, slot, watch, sub := turnFixture(t, true)
	idle := armTurn(m, row, h, slot, watch)
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	m.options.turnProbe = func(ctx context.Context, _ *pty.Handle) turnProbeResult {
		close(entered)
		select {
		case <-ctx.Done():
			return turnUnknown
		case <-release:
			return turnQuiet
		}
	}
	go func() {
		defer close(done)
		m.statusTick(context.Background(), row, h, slot, watch, idle.Add(45*time.Second))
	}()
	waitTurnSignal(t, entered)
	before := h.OutputRevision()
	if err := m.Input(context.Background(), row.ID, []byte("second\n")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "new actual output", func() bool { return h.OutputRevision() > before })
	close(release)
	waitTurnSignal(t, done)
	if n := turnCount(t, sub); n != 0 {
		t.Fatal("old probe published after new turn", n)
	}
	m.options.turnProbe = func(context.Context, *pty.Handle) turnProbeResult { return turnQuiet }
	next := armTurn(m, row, h, slot, watch)
	m.statusTick(context.Background(), row, h, slot, watch, next.Add(44*time.Second))
	if n := turnCount(t, sub); n != 0 {
		t.Fatal("new turn inherited old deadline", n)
	}
	m.statusTick(context.Background(), row, h, slot, watch, next.Add(45*time.Second))
	if n := turnCount(t, sub); n != 1 {
		t.Fatal("new turn never completed", n)
	}
}
func TestTurnAttentionLifecycleContentionRetainsCandidate(t *testing.T) {
	m, row, h, slot, watch, sub := turnFixture(t, false)
	idle := armTurn(m, row, h, slot, watch)
	slot.lifecycle.Lock()
	m.statusTick(context.Background(), row, h, slot, watch, idle.Add(45*time.Second))
	slot.lifecycle.Unlock()
	if n := turnCount(t, sub); n != 0 {
		t.Fatal(n)
	}
	m.statusTick(context.Background(), row, h, slot, watch, idle.Add(47*time.Second))
	if n := turnCount(t, sub); n != 1 {
		t.Fatal("contention consumed pending turn", n)
	}
}
func TestTurnAttentionOldIdleReadoptionAndEligibility(t *testing.T) {
	m, row, h, slot, _, sub := turnFixture(t, false)
	old := newStatusWatch(h, true)
	m.statusTick(context.Background(), row, h, slot, old, h.LastOutputAt().Add(24*time.Hour))
	if n := turnCount(t, sub); n != 0 {
		t.Fatal("old readopted idle", n)
	}
	for _, source := range []string{"channel", "insights", "workflow", "review", "skilleval", "skillreview", "product-analysis", "swarm", "canvas_assist", "mockup_assist", "db_assist", "browser_summarize", "assistant"} {
		copy := row
		copy.Meta = []byte(`{"source":"` + source + `"}`)
		w := newStatusWatch(h, false)
		idle := armTurn(m, copy, h, slot, w)
		m.statusTick(context.Background(), copy, h, slot, w, idle.Add(45*time.Second))
		if n := turnCount(t, sub); n != 0 {
			t.Fatal(source, n)
		}
	}
	for _, copy := range []sessionmodel.Session{func() sessionmodel.Session { s := row; s.Provider = "shell"; return s }(), func() sessionmodel.Session { s := row; s.Kind = sessionmodel.Connection; return s }()} {
		w := newStatusWatch(h, false)
		idle := armTurn(m, copy, h, slot, w)
		m.statusTick(context.Background(), copy, h, slot, w, idle.Add(45*time.Second))
		if n := turnCount(t, sub); n != 0 {
			t.Fatal(copy, n)
		}
	}
}
func TestTurnAttentionRemovedGenerationCannotPublish(t *testing.T) {
	m, row, h, slot, watch, sub := turnFixture(t, false)
	idle := armTurn(m, row, h, slot, watch)
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	m.options.turnProbe = func(context.Context, *pty.Handle) turnProbeResult { close(entered); <-release; return turnQuiet }
	go func() {
		defer close(done)
		m.statusTick(context.Background(), row, h, slot, watch, idle.Add(45*time.Second))
	}()
	waitTurnSignal(t, entered)
	if err := m.Remove(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	waitTurnSignal(t, done)
	if n := turnCount(t, sub); n != 0 {
		t.Fatal("removed generation published", n)
	}
}
func TestTurnProbeRequiresOwnedKnownProcessEvidence(t *testing.T) {
	_, _, h, _, _, _ := turnFixture(t, false)
	root := uint32(h.PID())
	for _, tc := range []struct {
		name          string
		before, after []agentProcRow
		err           error
		want          turnProbeResult
	}{
		{"quiet", []agentProcRow{{root, 1, 900}}, []agentProcRow{{root, 1, 1000}}, nil, turnQuiet},
		{"sibling-busy", []agentProcRow{{root, 1, 0}, {root + 1, 1, 0}}, []agentProcRow{{root, 1, 0}, {root + 1, 1, 1000}}, nil, turnQuiet},
		{"descendant-busy", []agentProcRow{{root, 1, 0}, {root + 1, root, 0}}, []agentProcRow{{root, 1, 0}, {root + 1, root, 31}}, nil, turnBusy},
		{"missing-root", nil, nil, nil, turnUnknown},
		{"scan-error", nil, nil, errors.New("ps failed"), turnUnknown},
		{"declining-cpu", []agentProcRow{{root, 1, 0}, {root + 1, root, 100}}, []agentProcRow{{root, 1, 0}}, nil, turnUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			got := sampleTurnTree(context.Background(), h, func(context.Context) ([]agentProcRow, error) {
				calls++
				if calls == 1 {
					return tc.before, tc.err
				}
				return tc.after, tc.err
			}, func(context.Context) error { return nil })
			if got != tc.want {
				t.Fatal(got, tc.want)
			}
		})
	}
	for _, raw := range []string{"bad row", "1 0 NaN", "1 0 1:garbage", "1 0 18446744073709551615-0:00", "1 0 0:00 extra"} {
		if _, err := parseTurnProcessTable(raw); err == nil {
			t.Fatal("malformed accepted", raw)
		}
	}
	if _, ok := turnDescendantCPU(root, []agentProcRow{{root, 1, 0}, {root + 1, root, math.MaxUint64}, {root + 2, root, 1}}); ok {
		t.Fatal("overflow accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	got := sampleTurnTree(ctx, h, func(context.Context) ([]agentProcRow, error) { return []agentProcRow{{root, 1, 0}}, nil }, func(ctx context.Context) error { cancel(); return ctx.Err() })
	if got != turnUnknown {
		t.Fatal("cancelled sample", got)
	}
}

func waitTurnSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("owned turn signal timed out")
	}
}
func TestTurnAttentionActualObserverCancellationJoinsProbe(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(map[bool]string{false: "retire", true: "restart"}[restart], func(t *testing.T) {
			m, _, sub, ws := fixture(t)
			ticks := make(chan time.Time, 4)
			entered, probeDone := make(chan struct{}), make(chan struct{})
			m.options.statusTickSource = ticks
			m.options.turnProbe = func(ctx context.Context, _ *pty.Handle) turnProbeResult {
				close(entered)
				<-ctx.Done()
				close(probeDone)
				return turnUnknown
			}
			provider := "fixture-agent"
			row, err := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "stty -echo; printf 'owned-turn\\n'; while IFS= read -r line; do :; done"}, CWD: &ws.RootPath})
			if err != nil {
				t.Fatal(err)
			}
			h := m.LiveHandle(row.ID)
			eventually(t, "owned observer output", func() bool { return h.OutputRevision() > 0 })
			output := h.LastOutputAt()
			idle := output.Add(workingWindow)
			ticks <- output
			ticks <- idle
			ticks <- idle.Add(45 * time.Second)
			waitTurnSignal(t, entered)
			shutdownDone := make(chan struct{})
			var shutdownError error
			go func() {
				defer close(shutdownDone)
				if restart {
					_, _, shutdownError = m.ShutdownForRestart(context.Background())
				} else {
					_, shutdownError = m.ShutdownAndRetire(context.Background())
				}
			}()
			waitTurnSignal(t, probeDone)
			waitTurnSignal(t, shutdownDone)
			if shutdownError != nil {
				t.Fatal(shutdownError)
			}
			if n := turnCount(t, sub); n != 0 {
				t.Fatal("cancelled observer published", n)
			}
			m.mu.Lock()
			remaining := len(m.observers)
			m.mu.Unlock()
			if remaining != 0 {
				t.Fatal("manager returned with observer users", remaining)
			}
		})
	}
}

func TestTurnAttentionConfirmationUsesUnsignedSetting(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
		wait  time.Duration
		want  int
	}{
		{"zero", uint64(0), 0, 1},
		{"short", uint64(3), 3 * time.Second, 1},
		{"invalid-fallback", "0", 44 * time.Second, 0},
		{"large", uint64(math.MaxUint64), 24 * time.Hour, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, row, h, slot, watch, sub := turnFixture(t, false)
			m.options.Settings = idlePolicySettings{"idle_notice_confirm_secs": tc.value}
			idle := armTurn(m, row, h, slot, watch)
			m.statusTick(context.Background(), row, h, slot, watch, idle.Add(tc.wait))
			if n := turnCount(t, sub); n != tc.want {
				t.Fatal(n, tc.want)
			}
		})
	}
}
func TestTurnAttentionNoActualOutputCannotArm(t *testing.T) {
	m, repo, sub, ws := fixture(t)
	m.options.statusTickSource = make(chan time.Time)
	m.options.turnProbe = func(context.Context, *pty.Handle) turnProbeResult { return turnQuiet }
	row := shell(t, m, ws, "stty -echo; while IFS= read -r line; do :; done")
	h := m.LiveHandle(row.ID)
	if h.OutputRevision() != 0 {
		t.Fatal("fixture unexpectedly produced bytes")
	}
	if err := repo.Pool().WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE sessions SET kind=?,provider=? WHERE id=?", sessionmodel.Agent, "fixture-agent", row.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	row.Kind, row.Provider = sessionmodel.Agent, "fixture-agent"
	w := newStatusWatch(h, false)
	idle := armTurn(m, row, h, m.slot(row.ID), w)
	m.statusTick(context.Background(), row, h, m.slot(row.ID), w, idle.Add(24*time.Hour))
	if n := turnCount(t, sub); n != 0 {
		t.Fatal("clock age fabricated a completed turn", n)
	}
}
func TestTurnAttentionReplacementIdleDoesNotAcceptOldProbe(t *testing.T) {
	m, row, h, slot, watch, sub := turnFixture(t, false)
	idle := armTurn(m, row, h, slot, watch)
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	m.options.turnProbe = func(context.Context, *pty.Handle) turnProbeResult { close(entered); <-release; return turnQuiet }
	go func() {
		defer close(done)
		m.statusTick(context.Background(), row, h, slot, watch, idle.Add(45*time.Second))
	}()
	waitTurnSignal(t, entered)
	next, err := m.Restart(context.Background(), row.ID, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "stty -echo; printf 'replacement\\n'; while IFS= read -r line; do :; done"}})
	if err != nil {
		t.Fatal(err)
	}
	replacement := m.LiveHandle(row.ID)
	eventually(t, "replacement actual output", func() bool { return replacement.OutputRevision() > 0 })
	if err := m.repo.UpdateStatus(context.Background(), row.ID, sessionmodel.Idle); err != nil {
		t.Fatal(err)
	}
	close(release)
	waitTurnSignal(t, done)
	if n := turnCount(t, sub); n != 0 {
		t.Fatal("old generation published for Idle replacement", n)
	}
	m.options.turnProbe = func(context.Context, *pty.Handle) turnProbeResult { return turnQuiet }
	next.Kind, next.Provider = sessionmodel.Agent, "fixture-agent"
	w := newStatusWatch(replacement, false)
	at := armTurn(m, next, replacement, slot, w)
	m.statusTick(context.Background(), next, replacement, slot, w, at.Add(45*time.Second))
	if n := turnCount(t, sub); n != 1 {
		t.Fatal("replacement lost its own turn", n)
	}
}
