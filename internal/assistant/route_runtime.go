package assistant

import (
	"context"
	"fmt"
	"otto/internal/assistantrepo"
	"otto/internal/core"
	"strings"
)

// CheckTurnText applies the same source validation to REST preview and send.
func CheckTurnText(text string) error { return checkText("text", text, MaxTurnBytes) }

// SetRoute persists the caller-owned pin and its actual system turn/event. The
// provider session switches only on the next message, as in the source handler.
func (s *Threads) SetRoute(ctx context.Context, owner, id string, provider, model, account *string) (assistantrepo.Thread, error) {
	before, e := s.repo.GetThread(ctx, owner, id)
	if e != nil {
		return before, e
	}
	p := ""
	if provider != nil {
		p = strings.TrimSpace(*provider)
	}
	nonempty := func(v *string) *string {
		if v != nil && strings.TrimSpace(*v) != "" {
			return v
		}
		return nil
	}
	if p != "" {
		if !ValidProvider(p) {
			return before, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("provider '%s'", p)}
		}
		model = nonempty(model)
		account = nonempty(account)
		if e = s.repo.SetThreadPin(ctx, id, true, &p, model, account); e != nil {
			return before, e
		}
		label := DisplayProvider(p)
		if model != nil {
			label += " · " + *model
		}
		s.systemTurn(ctx, owner, id, "route", "Pinned to "+label+". It takes over from the next message.", wire(map[string]any{"pinned": true, "provider": p, "model": model}))
	} else {
		if e = s.repo.SetThreadPin(ctx, id, false, nil, nil, nil); e != nil {
			return before, e
		}
		if before.RoutePinned {
			s.systemTurn(ctx, owner, id, "route", "Unpinned — Otto picks the model per message again.", wire(map[string]any{"pinned": false}))
		}
	}
	row, e := s.repo.GetThread(ctx, owner, id)
	if e != nil {
		return row, e
	}
	return s.WithStatus(ctx, row), nil
}
