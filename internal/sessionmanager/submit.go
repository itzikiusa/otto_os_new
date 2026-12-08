package sessionmanager

import (
	"context"
	"otto/internal/core"
	"strings"
	"time"
	"unicode"
)

func BracketedPaste(text string) []byte {
	var out strings.Builder
	out.WriteString("\x1b[200~")
	for _, r := range text {
		if !unicode.IsControl(r) || r == '\n' || r == '\t' {
			out.WriteRune(r)
		}
	}
	out.WriteString("\x1b[201~")
	return []byte(out.String())
}
func pasteDelay(ctx context.Context) error {
	timer := time.NewTimer(200 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (m *Manager) SubmitText(ctx context.Context, id, text string) error {
	s := m.inputSlot(id)
	s.submit.Lock()
	defer s.submit.Unlock()
	if e := m.Input(ctx, id, BracketedPaste(text)); e != nil {
		return e
	}
	if e := pasteDelay(ctx); e != nil {
		return e
	}
	return m.Input(ctx, id, []byte("\r"))
}
func (m *Manager) HumanSubmitText(ctx context.Context, id, user string, scoped bool, text string) error {
	return m.HumanSubmitTextChecked(ctx, id, user, scoped, text, nil)
}
func (m *Manager) HumanSubmitTextChecked(ctx context.Context, id, user string, scoped bool, text string, reauthorize func(context.Context) error) error {
	s := m.inputSlot(id)
	s.submit.Lock()
	defer s.submit.Unlock()
	s.control.Lock()
	h, e := m.liveFor(s)
	if e != nil {
		s.control.Unlock()
		return e
	}
	if e = s.authority.human(user, scoped, false, h.SpawnSeq()); e != nil {
		s.control.Unlock()
		return e
	}
	authorization := s.authority.authorization()
	s.control.Unlock()
	m.noteEngaged(s)
	if e = m.writeCapturePTY(ctx, id, h, BracketedPaste(text), authorization); e != nil {
		return e
	}
	if e = pasteDelay(ctx); e != nil {
		return e
	}
	if reauthorize != nil {
		if e = reauthorize(ctx); e != nil {
			return e
		}
	}
	if current := m.LiveHandle(id); current == nil || current.SpawnSeq() != h.SpawnSeq() {
		return failure(core.Conflict, "session process changed before submit")
	}
	return m.writeCapturePTY(ctx, id, h, []byte("\r"), authorization)
}
