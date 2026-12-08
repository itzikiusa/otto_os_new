// Package hostops replaces platform SDK operations through authenticated,
// caller-scoped native providers without broadening the source capabilities.
package hostops

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"otto/internal/desktop/bridge"
)

type WindowAction uint8

const (
	Close WindowAction = iota
	StartDragging
	ToggleMaximize
	Focus
	Destroy
)

type Backend interface {
	Window(context.Context, bridge.Caller, WindowAction) error
	Zoom(context.Context, bridge.Caller, float64) error
	SetCloseGuard(context.Context, bridge.Caller, bool, func() bool) error
	Open(context.Context, bridge.Caller, string, *string) error
	Notify(context.Context, bridge.Caller, bridge.NotificationOptions) error
}
type guardRecord struct {
	caller  bridge.Caller
	pending string
}
type Service struct {
	backend      Backend
	events       bridge.EventSink
	diagnostic   func(error)
	mu           sync.Mutex
	guardInstall sync.Mutex
	guards       map[bridge.EventTarget]guardRecord
	pending      map[string]bridge.EventTarget
}

func New(backend Backend, events bridge.EventSink, diagnostic func(error)) *Service {
	if diagnostic == nil {
		diagnostic = func(err error) { log.Printf("native host operation: %v", err) }
	}
	return &Service{backend: backend, events: events, diagnostic: diagnostic, guards: map[bridge.EventTarget]guardRecord{}, pending: map[string]bridge.EventTarget{}}
}
func authorize(ctx context.Context, c bridge.Caller) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !c.Valid() {
		return bridge.ErrUnauthorized
	}
	return nil
}
func (s *Service) window(ctx context.Context, c bridge.Caller, a WindowAction) error {
	if err := authorize(ctx, c); err != nil {
		return err
	}
	if s.backend == nil {
		return bridge.ErrUnavailable
	}
	return s.backend.Window(ctx, c, a)
}
func (s *Service) WindowClose(ctx context.Context, c bridge.Caller) error {
	return s.window(ctx, c, Close)
}
func (s *Service) WindowStartDragging(ctx context.Context, c bridge.Caller) error {
	return s.window(ctx, c, StartDragging)
}
func (s *Service) WindowToggleMaximize(ctx context.Context, c bridge.Caller) error {
	return s.window(ctx, c, ToggleMaximize)
}

// Not in the source default window capability: do not turn an API method's
// existence into new page authority. Focus remains an internal backend action.
func (s *Service) WindowSetFocus(context.Context, bridge.Caller) error { return bridge.ErrUnauthorized }
func (s *Service) WebviewSetZoom(ctx context.Context, c bridge.Caller, scale float64) error {
	if err := authorize(ctx, c); err != nil {
		return err
	}
	if s.backend == nil {
		return bridge.ErrUnavailable
	}
	return s.backend.Zoom(ctx, c, scale)
}
func (s *Service) WindowCloseGuard(ctx context.Context, c bridge.Caller, enabled bool) error {
	if err := authorize(ctx, c); err != nil {
		return err
	}
	if s.backend == nil || enabled && s.events == nil {
		return bridge.ErrUnavailable
	}
	// Serialize installation/rollback without holding the callback's state mutex
	// across a native call: windowShouldClose may fire synchronously inside it.
	s.guardInstall.Lock()
	defer s.guardInstall.Unlock()
	target := c.NativeTarget()
	s.mu.Lock()
	for t, g := range s.guards {
		if !g.caller.Valid() {
			delete(s.pending, g.pending)
			delete(s.guards, t)
		}
	}
	old, hadOld := s.guards[target]
	if hadOld {
		delete(s.pending, old.pending)
	}
	if enabled {
		s.guards[target] = guardRecord{caller: c}
	} else {
		delete(s.guards, target)
	}
	s.mu.Unlock()
	if err := s.backend.SetCloseGuard(ctx, c, enabled, func() bool { return s.closeRequested(c) }); err != nil {
		s.mu.Lock()
		if current, ok := s.guards[target]; ok {
			delete(s.pending, current.pending)
		}
		if hadOld {
			s.guards[target] = old
			if old.pending != "" {
				s.pending[old.pending] = target
			}
		} else {
			delete(s.guards, target)
		}
		s.mu.Unlock()
		return err
	}
	return nil
}
func (s *Service) closeRequested(c bridge.Caller) bool {
	if !c.Valid() {
		return false
	}
	target := c.NativeTarget()
	s.mu.Lock()
	g, ok := s.guards[target]
	if !ok {
		s.mu.Unlock()
		return false
	}
	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		s.mu.Unlock()
		s.diagnostic(err)
		return true
	}
	token := hex.EncodeToString(tokenBytes)
	delete(s.pending, g.pending)
	g.pending = token
	s.guards[target] = g
	s.pending[token] = target
	s.mu.Unlock()
	raw, _ := json.Marshal(struct {
		RequestID string `json:"requestId"`
	}{token})
	if err := s.events.Deliver(context.Background(), target, "otto://window-close-requested", raw); err != nil {
		s.diagnostic(err)
	}
	return true
}
func (s *Service) WindowCloseDecide(ctx context.Context, c bridge.Caller, requestID string, allow bool) error {
	if err := authorize(ctx, c); err != nil {
		return err
	}
	target := c.NativeTarget()
	s.mu.Lock()
	owner, ok := s.pending[requestID]
	g, guarded := s.guards[target]
	if !ok || owner != target || !guarded || g.pending != requestID {
		s.mu.Unlock()
		return bridge.ErrUnauthorized
	}
	delete(s.pending, requestID)
	g.pending = ""
	s.guards[target] = g
	s.mu.Unlock()
	if !allow {
		return nil
	}
	return s.window(ctx, c, Destroy)
}
func (s *Service) OpenURL(context.Context, bridge.Caller, bridge.OpenURLArgs) error {
	return bridge.ErrUnauthorized
}
func word(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) || unicode.In(r, unicode.Nl, unicode.Pc) || r == '\u200c' || r == '\u200d'
}
func shellAllowed(target string) bool {
	for _, prefix := range []string{"mailto:", "tel:", "http://", "https://"} {
		rest, ok := strings.CutPrefix(target, prefix)
		if !ok {
			continue
		}
		first, n := utf8.DecodeRuneInString(rest)
		if n == 0 || !word(first) {
			return false
		}
		remaining := rest[n:]
		return remaining != "" && !strings.HasPrefix(remaining, "\n")
	}
	return false
}
func shellProgram(raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	program := strings.ToLower(*raw)
	names := map[string]string{"open": "open", "start": "start", "xdg-open": "xdg-open", "gio": "gio", "gnome-open": "gnome-open", "kde-open": "kde-open", "wslview": "wslview", "firefox": "Firefox", "chrome": "Google Chrome", "google chrome": "Google Chrome", "chromium": "Chromium", "safari": "Safari"}
	name, ok := names[program]
	if !ok {
		return nil, fmt.Errorf("%w: unknown program name", bridge.ErrArguments)
	}
	return &name, nil
}
func (s *Service) ShellOpen(ctx context.Context, c bridge.Caller, a bridge.ShellOpenArgs) error {
	if err := authorize(ctx, c); err != nil {
		return err
	}
	program, err := shellProgram(a.With)
	if err != nil {
		return err
	}
	if !shellAllowed(a.Path) {
		return bridge.ErrUnauthorized
	}
	if s.backend == nil {
		return bridge.ErrUnavailable
	}
	return s.backend.Open(ctx, c, a.Path, program)
}

// These are the actual locked desktop plugin's pure contract, not OS grants.
func (s *Service) NotificationPermission(ctx context.Context, c bridge.Caller) (*bool, error) {
	if err := authorize(ctx, c); err != nil {
		return nil, err
	}
	granted := true
	return &granted, nil
}
func (s *Service) NotificationRequestPermission(ctx context.Context, c bridge.Caller) (string, error) {
	if err := authorize(ctx, c); err != nil {
		return "", err
	}
	return "granted", nil
}
func (s *Service) NotificationNotify(ctx context.Context, c bridge.Caller, n bridge.NotificationOptions) error {
	if err := authorize(ctx, c); err != nil {
		return err
	}
	if s.backend == nil {
		return bridge.ErrUnavailable
	}
	if n.Title == nil {
		title := "Otto"
		n.Title = &title
	}
	if err := s.backend.Notify(ctx, c, n); err != nil {
		s.diagnostic(err)
	}
	return nil
}
