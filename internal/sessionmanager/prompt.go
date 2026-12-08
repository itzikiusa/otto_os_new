package sessionmanager

import (
	"context"
	"otto/internal/textutil"
	"strings"
	"time"
	"unicode"
)

const tuiStartupWait = 90 * time.Second
const tuiPoll = 250 * time.Millisecond
const tuiSettle = 600 * time.Millisecond
const PasteToEnter = 250 * time.Millisecond
const pasteEchoWait = 8 * time.Second
const pasteLateWait = 20 * time.Second
const pasteBusyQuiet = 1500 * time.Millisecond
const dispatchWait = 6 * time.Second
const dispatchPoll = 250 * time.Millisecond
const extraSettleCap = 5 * time.Second
const extraSettlePoll = 100 * time.Millisecond

type SubmitOptions struct {
	EchoWait    bool
	ExtraSettle *time.Duration
}
type RunGuard func(context.Context) bool

func active(ctx context.Context, run RunGuard) bool {
	return ctx.Err() == nil && (run == nil || run(ctx))
}
func tuiReady(empty, settled, deadline, strict bool) *bool {
	if !empty && settled {
		v := true
		return &v
	}
	if deadline {
		v := !(strict && empty)
		return &v
	}
	return nil
}
func pause(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
func (m *Manager) waitForTUI(ctx context.Context, id string, strict bool, run RunGuard) bool {
	deadline := time.Now().Add(tuiStartupWait)
	for {
		h := m.promptHandle(ctx, id)
		if h == nil || !active(ctx, run) || h.HasExited() {
			return false
		}
		verdict := tuiReady(len(h.Scrollback(1)) == 0, time.Since(h.LastOutputAt()) >= tuiSettle, !time.Now().Before(deadline), strict)
		if verdict != nil {
			return *verdict
		}
		if !pause(ctx, tuiPoll) {
			return false
		}
	}
}
func (m *Manager) WaitForTUI(ctx context.Context, id string) bool {
	return m.waitForTUI(ctx, id, false, nil)
}
func (m *Manager) Dispatched(ctx context.Context, id string, before *time.Time) bool {
	if before == nil {
		return false
	}
	deadline := time.Now().Add(dispatchWait)
	for {
		h := m.promptHandle(ctx, id)
		if h == nil {
			return false
		}
		if h.LastOutputAt().After(*before) {
			return true
		}
		if !time.Now().Before(deadline) || !pause(ctx, dispatchPoll) {
			return false
		}
	}
}

// With no options, SubmitPrompt is the source free helper's VERIFIED path.
// Passing SubmitOptions{} selects the explicit legacy manager-method behavior.
func (m *Manager) SubmitPrompt(ctx context.Context, id, prompt string, options ...SubmitOptions) bool {
	opts := SubmitOptions{EchoWait: true}
	if len(options) > 0 {
		opts = options[0]
	}
	_, ok := m.SubmitPromptAt(ctx, id, prompt, opts)
	return ok
}
func (m *Manager) SubmitPromptAt(ctx context.Context, id, prompt string, opts SubmitOptions) (*time.Time, bool) {
	return m.submitGuarded(ctx, id, prompt, opts, nil)
}
func (m *Manager) SubmitPromptWhile(ctx context.Context, id, prompt string, opts SubmitOptions, run RunGuard) (*time.Time, bool) {
	return m.submitGuarded(ctx, id, prompt, opts, run)
}
func (m *Manager) submitGuarded(ctx context.Context, id, prompt string, opts SubmitOptions, run RunGuard) (*time.Time, bool) {
	if !m.waitForTUI(ctx, id, opts.EchoWait, run) {
		return nil, false
	}
	if opts.ExtraSettle != nil {
		m.waitQuiet(ctx, id, *opts.ExtraSettle)
	}
	s := m.promptSlot(ctx, id)
	if s == nil {
		return nil, false
	}
	s.submit.Lock()
	defer s.submit.Unlock()
	if !active(ctx, run) {
		return nil, false
	}
	var before *time.Time
	if h := m.promptHandle(ctx, id); h != nil {
		t := h.LastOutputAt()
		before = &t
	}
	pasted := false
	if opts.EchoWait {
		pasted = m.pasteUntilEchoed(ctx, id, prompt, run)
	} else {
		pasted = m.Input(ctx, id, BracketedPaste(prompt)) == nil
		if !pause(ctx, PasteToEnter) {
			return nil, false
		}
	}
	if !pasted || !active(ctx, run) {
		return nil, false
	}
	m.enterUntilDispatched(ctx, id, run)
	return before, true
}
func (m *Manager) ResubmitPrompt(ctx context.Context, id, prompt string) {
	s := m.promptSlot(ctx, id)
	if s == nil {
		return
	}
	s.submit.Lock()
	defer s.submit.Unlock()
	_ = m.Input(ctx, id, BracketedPaste(prompt))
	if pause(ctx, PasteToEnter) {
		m.enterUntilDispatched(ctx, id, nil)
	}
}
func (m *Manager) enterUntilDispatched(ctx context.Context, id string, run RunGuard) {
	var before *time.Time
	if h := m.promptHandle(ctx, id); h != nil {
		t := h.LastOutputAt()
		before = &t
	}
	_ = m.Input(ctx, id, []byte("\r"))
	if !m.Dispatched(ctx, id, before) && active(ctx, run) {
		_ = m.Input(ctx, id, []byte("\r"))
	}
}
func (m *Manager) waitQuiet(ctx context.Context, id string, quiet time.Duration) {
	deadline := time.Now().Add(extraSettleCap)
	for {
		h := m.promptHandle(ctx, id)
		if h == nil || time.Since(h.LastOutputAt()) >= quiet || !time.Now().Before(deadline) {
			return
		}
		if !pause(ctx, extraSettlePoll) {
			return
		}
	}
}
func (m *Manager) pasteUntilEchoed(ctx context.Context, id, prompt string, run RunGuard) bool {
	probe := pasteProbe(prompt)
	for attempt := 0; attempt < 2; attempt++ {
		if attempt == 1 {
			if !active(ctx, run) {
				return true
			}
			_ = m.Input(ctx, id, []byte{0x15})
			if !pause(ctx, PasteToEnter) {
				return false
			}
		}
		wrote := m.Input(ctx, id, BracketedPaste(prompt)) == nil
		if attempt == 0 && !wrote {
			return false
		}
		if !pause(ctx, PasteToEnter) {
			return false
		}
		deadline := time.Now().Add(pasteEchoWait)
		late := deadline.Add(pasteLateWait)
		for !m.pasteEchoedFor(ctx, id, probe) {
			if !active(ctx, run) {
				return false
			}
			now := time.Now()
			if !now.Before(late) || (!now.Before(deadline) && !m.tuiBusyFor(ctx, id)) {
				break
			}
			if !pause(ctx, PasteToEnter) {
				return false
			}
		}
		if m.pasteEchoedFor(ctx, id, probe) {
			return true
		}
		if attempt == 0 {
			if !pause(ctx, 2*time.Second) {
				return false
			}
			if m.pasteEchoedFor(ctx, id, probe) {
				return true
			}
		}
	}
	return true
}
func normalizeWS(s string) string { return strings.Join(strings.Fields(s), " ") }
func pasteProbe(prompt string) string {
	line := ""
	for _, candidate := range strings.Split(prompt, "\n") {
		if strings.TrimSpace(candidate) != "" {
			line = candidate
			break
		}
	}
	r := []rune(normalizeWS(line))
	if len(r) > 40 {
		r = r[:40]
	}
	return string(r)
}
func screenShowsPaste(screen, probe string) bool {
	if strings.Contains(screen, probe) {
		return true
	}
	lower := strings.ToLower(screen)
	return strings.Contains(lower, "[pasted content ") || strings.Contains(lower, "[pasted text #")
}
func strippedPaste(raw []byte) string {
	var out strings.Builder
	for _, r := range textutil.StripANSIBytes(raw) {
		if r == '\n' || r == '\r' || r == '\t' {
			out.WriteByte(' ')
		} else if !unicode.IsControl(r) {
			out.WriteRune(r)
		}
	}
	return out.String()
}
func (m *Manager) pasteEchoed(id, probe string) bool {
	return m.pasteEchoedFor(context.Background(), id, probe)
}
func (m *Manager) pasteEchoedFor(ctx context.Context, id, probe string) bool {
	if probe == "" {
		return true
	}
	h := m.promptHandle(ctx, id)
	if h == nil {
		return false
	}
	rows := h.ScreenRows()
	for _, text := range []string{strings.Join(rows, " "), strings.Join(rows, ""), strippedPaste(h.Scrollback(200))} {
		if screenShowsPaste(normalizeWS(text), probe) {
			return true
		}
	}
	return false
}
func (m *Manager) tuiBusy(id string) bool { return m.tuiBusyFor(context.Background(), id) }
func (m *Manager) tuiBusyFor(ctx context.Context, id string) bool {
	h := m.promptHandle(ctx, id)
	return h != nil && time.Since(h.LastOutputAt()) < pasteBusyQuiet
}
