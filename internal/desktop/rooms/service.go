package rooms

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/windows"
)

// WithCaller runs on AppKit with the originating native frame/generation and
// current URL revalidated immediately before the callback. Implementations must
// use the host-private resolver, never a page-selected label or captured URL.
type Native interface {
	WithCaller(context.Context, bridge.Caller, func(string) error) error
	Windows(context.Context) ([]windows.Window, error)
	CreateView(context.Context, windows.ViewSpec) error
	Focus(context.Context, string) error
}
type Service struct {
	mu         sync.RWMutex
	native     Native
	open       map[string]bridge.HostRoomContext
	opening    chan struct{}
	nextInvite atomic.Uint64
	nextHosted atomic.Uint64
	closed     atomic.Bool
}

var _ bridge.RoomService = (*Service)(nil)

func New(native Native) *Service {
	return &Service{native: native, open: map[string]bridge.HostRoomContext{}, opening: make(chan struct{}, 1)}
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
func (s *Service) OpenRoomWindow(ctx context.Context, caller bridge.Caller, raw string) (string, error) {
	if err := s.ready(ctx); err != nil {
		return "", err
	}
	label := ""
	err := s.native.WithCaller(ctx, caller, func(liveURL string) error {
		if !trustedInvitationCaller(caller.Label(), liveURL) {
			return errors.New("Join rooms from Otto's local Join room screen")
		}
		invitation, err := parseInvitation(raw)
		if err != nil {
			return err
		}
		if err := s.ready(ctx); err != nil {
			return err
		}
		if !caller.Valid() {
			return bridge.ErrUnauthorized
		}
		label = fmt.Sprintf("room-%d", s.nextInvite.Add(1))
		spec, err := windows.NewViewSpec(windows.RoleInvitation, label, invitation.URL, "Otto room — "+invitation.Origin)
		if err == nil {
			err = s.native.CreateView(ctx, spec)
		}
		if err != nil {
			return errors.New("Otto could not open the room window")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return label, nil
}
func (s *Service) OpenHostRoomWindow(ctx context.Context, caller bridge.Caller, args bridge.HostRoomArgs) (string, error) {
	contextValue, err := parseContext(args.Origin, args.Credential)
	if err != nil {
		return "", err
	}
	if err := s.ready(ctx); err != nil {
		return "", err
	}
	// This serializes construction without keeping the credential map locked
	// across native creation/focus callbacks or first-document context lookup.
	select {
	case s.opening <- struct{}{}:
		defer func() { <-s.opening }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	label := ""
	err = s.native.WithCaller(ctx, caller, func(liveURL string) error {
		if !trustedHostedCaller(caller.Label(), liveURL) {
			return errors.New("Open hosted rooms from Otto's local session screen")
		}
		if err := s.ready(ctx); err != nil {
			return err
		}
		s.mu.RLock()
		existing := ""
		for candidate, value := range s.open {
			if value.Origin == contextValue.Origin && value.Credential.RoomID == contextValue.Credential.RoomID {
				existing = candidate
				break
			}
		}
		s.mu.RUnlock()
		if existing != "" {
			live, err := s.native.Windows(ctx)
			if err != nil {
				return err
			}
			for _, view := range live {
				if view.Label == existing {
					_ = s.native.Focus(ctx, existing)
					label = existing
					return nil
				}
			}
			s.Destroyed(existing)
		}
		label = fmt.Sprintf("host-room-%d", s.nextHosted.Add(1))
		s.mu.Lock()
		if s.closed.Load() {
			s.mu.Unlock()
			return bridge.ErrUnavailable
		}
		s.open[label] = contextValue
		s.mu.Unlock()
		spec, err := windows.NewViewSpec(windows.RoleHostedRoom, label, "wails://wails/index.html#/room-host/"+contextValue.Credential.RoomID, "Otto room")
		if err == nil {
			if ctx.Err() != nil || !caller.Valid() {
				s.Destroyed(label)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return bridge.ErrUnauthorized
			}
			err = s.native.CreateView(ctx, spec)
		}
		if err != nil {
			s.Destroyed(label)
			return errors.New("Otto could not open the hosted room window")
		}
		_ = s.native.Focus(ctx, label)
		return nil
	})
	if err != nil {
		return "", err
	}
	return label, nil
}
func (s *Service) GetHostRoomContext(ctx context.Context, caller bridge.Caller) (bridge.HostRoomContext, error) {
	unavailable := errors.New("Hosted room context is unavailable")
	if err := s.ready(ctx); err != nil {
		return bridge.HostRoomContext{}, err
	}
	var value bridge.HostRoomContext
	err := s.native.WithCaller(ctx, caller, func(liveURL string) error {
		if !numbered(caller.Label(), "host-room-") {
			return unavailable
		}
		s.mu.RLock()
		candidate, ok := s.open[caller.Label()]
		s.mu.RUnlock()
		if !ok || !allowsHosted(candidate.Credential.RoomID, liveURL) {
			return unavailable
		}
		value = candidate
		return nil
	})
	if err != nil {
		return bridge.HostRoomContext{}, err
	}
	return value, nil
}

// A preventable close request must not call Destroyed: the live view still owns
// its context. Only actual native destruction or build rollback drops the copy.
func (s *Service) Destroyed(label string) {
	if !strings.HasPrefix(label, "host-room-") {
		return
	}
	s.mu.Lock()
	delete(s.open, label)
	s.mu.Unlock()
}
func (s *Service) Close() {
	s.closed.Store(true)
	s.mu.Lock()
	s.open = map[string]bridge.HostRoomContext{}
	s.mu.Unlock()
}
