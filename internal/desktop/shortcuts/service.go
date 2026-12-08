// Package shortcuts is the one owner of source global shortcut state. Native
// registration is injected; a registry without a real provider is unavailable.
package shortcuts

import (
	"context"
	"fmt"
	"log"
	"otto/internal/desktop/bridge"
	"otto/internal/rustdebug"
	"strings"
	"sync"
	"sync/atomic"
)

type Spec struct{ ID, Label, Default string }

var specs = []Spec{{"snip", "Take a snip", "Cmd+Ctrl+Shift+2"}, {"assistant", "Show or hide the assistant bar", "Alt+Space"}, {"assistant.voice", "Hold to talk to the assistant", ""}}

func Specs() []Spec { return append([]Spec{}, specs...) }
func findSpec(id string) (Spec, bool) {
	for _, s := range specs {
		if s.ID == id {
			return s, true
		}
	}
	return Spec{}, false
}

type Native interface {
	Register(context.Context, HotKey) error
	Unregister(context.Context, HotKey) error
	Close(context.Context) error
}
type Event struct {
	HotKey  HotKey
	Pressed bool
}
type Actions struct {
	Snip, Assistant func(context.Context) error
	Voice           func(context.Context, bool) error
	Error           func(error)
}
type Service struct {
	dir          string
	native       Native
	actions      Actions
	effect       chan struct{}
	mu           sync.RWMutex
	active       map[string]HotKey
	errors       map[string]string
	closed       atomic.Bool
	nativeClosed bool
}

var _ bridge.ShortcutService = (*Service)(nil)

func New(configDir string, native Native, actions Actions) *Service {
	return &Service{dir: configDir, native: native, actions: actions, effect: make(chan struct{}, 1), active: map[string]HotKey{}, errors: map[string]string{}}
}
func (s *Service) ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed.Load() || s.native == nil {
		return bridge.ErrUnavailable
	}
	return nil
}
func (s *Service) acquire(ctx context.Context) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	select {
	case s.effect <- struct{}{}:
		if err := s.ready(ctx); err != nil {
			<-s.effect
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) release() { <-s.effect }
func (s *Service) AccelFor(ctx context.Context, id string) (string, error) {
	if err := s.ready(ctx); err != nil {
		return "", err
	}
	spec, ok := findSpec(id)
	if !ok {
		return "", nil
	}
	if value, ok := loadConfig(s.dir)[id]; ok {
		return value, nil
	}
	return spec.Default, nil
}
func (s *Service) register(ctx context.Context, id, accel string) error {
	spec, ok := findSpec(id)
	if !ok {
		return fmt.Errorf("unknown shortcut id %s", rustdebug.Quote(id))
	}
	trimmed := strings.TrimSpace(accel)
	var next HotKey
	if trimmed != "" {
		var err error
		next, err = Parse(trimmed)
		if err != nil {
			return fmt.Errorf("invalid shortcut %s: %v", rustdebug.Quote(accel), err)
		}
	}
	s.mu.RLock()
	if trimmed != "" {
		for other, held := range s.active {
			if other != id && held == next {
				otherSpec, _ := findSpec(other)
				s.mu.RUnlock()
				return fmt.Errorf("%s is already used by \"%s\"", accel, otherSpec.Label)
			}
		}
	}
	previous, hadPrevious := s.active[id]
	s.mu.RUnlock()
	s.mu.Lock()
	delete(s.active, id)
	s.mu.Unlock()
	if hadPrevious {
		if trimmed != "" && previous == next {
			s.mu.Lock()
			s.active[id] = previous
			delete(s.errors, id)
			s.mu.Unlock()
			return nil
		}
		_ = s.native.Unregister(ctx, previous)
	}
	if trimmed == "" {
		s.mu.Lock()
		delete(s.errors, id)
		s.mu.Unlock()
		return nil
	}
	if err := s.native.Register(ctx, next); err != nil {
		message := fmt.Sprintf("could not register %s: %v", rustdebug.Quote(accel), err)
		if hadPrevious {
			if s.native.Register(ctx, previous) == nil {
				s.mu.Lock()
				s.active[id] = previous
				s.mu.Unlock()
			}
		}
		s.mu.Lock()
		s.errors[id] = message
		s.mu.Unlock()
		return fmt.Errorf("%s", message)
	}
	s.mu.Lock()
	s.active[spec.ID] = next
	delete(s.errors, spec.ID)
	s.mu.Unlock()
	return nil
}
func (s *Service) Set(ctx context.Context, id, accel string) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	if err := s.register(ctx, id, accel); err != nil {
		return err
	}
	config := loadConfig(s.dir)
	config[id] = strings.TrimSpace(accel)
	saveConfig(s.dir, config)
	return nil
}
func (s *Service) ShortcutsSet(ctx context.Context, args bridge.ShortcutSetArgs) error {
	return s.Set(ctx, args.ID, args.Accel)
}
func (s *Service) ShortcutsReset(ctx context.Context, id string) error {
	spec, ok := findSpec(id)
	if !ok {
		return fmt.Errorf("unknown shortcut id %s", rustdebug.Quote(id))
	}
	return s.Set(ctx, id, spec.Default)
}
func (s *Service) ShortcutsList(ctx context.Context) ([]bridge.ShortcutInfo, error) {
	if err := s.ready(ctx); err != nil {
		return nil, err
	}
	rows := make([]bridge.ShortcutInfo, 0, len(specs))
	for _, spec := range specs {
		accel, err := s.AccelFor(ctx, spec.ID)
		if err != nil {
			return nil, err
		}
		s.mu.RLock()
		_, active := s.active[spec.ID]
		message, hasError := s.errors[spec.ID]
		s.mu.RUnlock()
		row := bridge.ShortcutInfo{ID: spec.ID, Label: spec.Label, Accel: accel, Default: spec.Default, Active: active}
		if hasError {
			row.Error = &message
		}
		rows = append(rows, row)
	}
	return rows, nil
}
func (s *Service) Init(ctx context.Context) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	for _, spec := range specs {
		accel, err := s.AccelFor(ctx, spec.ID)
		if err != nil {
			return err
		}
		if err = s.register(ctx, spec.ID, accel); err != nil {
			if s.actions.Error != nil {
				s.actions.Error(err)
			} else {
				log.Printf("shortcut %s: global shortcut unavailable: %v", spec.ID, err)
			}
		}
	}
	return nil
}

// Dispatch receives native-owned chord identity, never a page-selected label.
// Registry locks are released before feature callbacks enter AppKit/services.
func (s *Service) Dispatch(ctx context.Context, event Event) error {
	if err := s.ready(ctx); err != nil {
		return err
	}
	id := ""
	s.mu.RLock()
	for candidate, held := range s.active {
		if held == event.HotKey {
			id = candidate
			break
		}
	}
	s.mu.RUnlock()
	if err := s.ready(ctx); err != nil {
		return err
	}
	switch id {
	case "snip":
		if event.Pressed {
			if s.actions.Snip == nil {
				return bridge.ErrUnavailable
			}
			return s.actions.Snip(ctx)
		}
	case "assistant":
		if event.Pressed {
			if s.actions.Assistant == nil {
				return bridge.ErrUnavailable
			}
			return s.actions.Assistant(ctx)
		}
	case "assistant.voice":
		if s.actions.Voice == nil {
			return bridge.ErrUnavailable
		}
		return s.actions.Voice(ctx, event.Pressed)
	}
	return nil // Source ignores releases/unregistered chords without broadcasting.
}
func (s *Service) Close(ctx context.Context) error {
	s.closed.Store(true)
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case s.effect <- struct{}{}:
		defer s.release()
	case <-ctx.Done():
		return ctx.Err()
	}
	if s.nativeClosed {
		return nil
	}
	if s.native == nil {
		return bridge.ErrUnavailable
	}
	if err := s.native.Close(ctx); err != nil {
		return err
	}
	s.nativeClosed = true
	s.mu.Lock()
	clear(s.active)
	s.mu.Unlock()
	return nil
}
