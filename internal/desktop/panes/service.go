// Package panes ports the native side-document ownership and lifecycle. A pane
// is one existing WKWebView; detach/return never creates a replacement document.
package panes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"otto/internal/desktop/bridge"
)

type Frame struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}
type WindowSnapshot struct {
	Frame       Frame   `json:"frame"`
	Scale       float64 `json:"scale"`
	Fullscreen  bool    `json:"fullscreen"`
	AlwaysOnTop bool    `json:"alwaysOnTop"`
	Maximized   bool    `json:"maximized"`
}
type ChildSpec struct {
	Host   string        `json:"host"`
	Child  string        `json:"child"`
	Route  string        `json:"route"`
	Bounds bridge.Bounds `json:"bounds"`
}
type ChildLayout struct {
	Host    string          `json:"host"`
	Mode    bridge.PaneMode `json:"mode"`
	Bounds  bridge.Bounds   `json:"bounds"`
	Visible bool            `json:"visible"`
}

// Native is implemented by the actual AppKit backend. It deliberately receives
// no page-selected pointers, host IDs or native handle guesses.
type Native interface {
	CreateChild(context.Context, ChildSpec) error
	Layout(context.Context, ChildLayout) error
	Snapshot(context.Context, string) (WindowSnapshot, error)
	CreateCompanion(context.Context, string) error
	Reparent(context.Context, string, string) error
	PreparePrimary(context.Context, string) error
	Fit(context.Context, string, Frame) error
	RestoreHost(context.Context, string, WindowSnapshot) error
	WindowAction(context.Context, string, string, *uint64) error
	Show(context.Context, string) error
	Focus(context.Context, string) error
	DestroyCompanion(context.Context, string) error
	CloseChild(context.Context, string) error
	Monitors(context.Context, string) ([]bridge.PaneMonitor, error)
}
type pair struct {
	Host        string
	Child       string
	Mode        bridge.PaneMode
	Bounds      bridge.Bounds
	Visible     bool
	Saved       *WindowSnapshot
	AlwaysOnTop bool
}
type Service struct {
	mu     sync.RWMutex
	pairs  map[string]pair
	action chan struct{}
	native Native
	events *bridge.EventRouter
}

func New(native Native, events *bridge.EventRouter) *Service {
	return &Service{pairs: map[string]pair{}, action: make(chan struct{}, 1), native: native, events: events}
}

var _ bridge.PaneService = (*Service)(nil)

func (s *Service) SetEvents(events *bridge.EventRouter) {
	s.mu.Lock()
	s.events = events
	s.mu.Unlock()
}
func (s *Service) eventRouter() *bridge.EventRouter {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.events
}
func companion(host string) string { return "otto-pane-window-" + host }
func hostLabel(label string) bool {
	if label == "main" {
		return true
	}
	n, ok := strings.CutPrefix(label, "w")
	if !ok || n == "" {
		return false
	}
	for _, b := range []byte(n) {
		if b < '0' || b > '9' {
			return false
		}
	}
	value, err := strconv.ParseUint(n, 10, 32)
	return err == nil && value >= 2
}
func local(c bridge.Caller) error {
	if !c.Valid() {
		return bridge.ErrUnauthorized
	}
	u, err := url.Parse(c.URL())
	if err != nil {
		return errors.New("Cannot validate pane caller")
	}
	route := strings.TrimLeft(u.EscapedFragment(), "/")
	module := strings.SplitN(strings.SplitN(route, "/", 2)[0], "?", 2)[0]
	asset := (u.Scheme == "wails" && u.Host == "wails") || (u.Scheme == "otto" && u.Host == "app")
	valid := asset && u.Port() == "" && u.User == nil && (u.Path == "" || u.Path == "/" || u.Path == "/index.html") && !strings.Contains(module, "%")
	switch module {
	case "room", "s", "bar", "tray":
		valid = false
	}
	if !valid {
		return errors.New("Panes require an Otto local document")
	}
	return nil
}
func validBounds(b bridge.Bounds) bool {
	return !math.IsNaN(b.X) && !math.IsNaN(b.Y) && !math.IsNaN(b.Width) && !math.IsNaN(b.Height) && !math.IsInf(b.X, 0) && !math.IsInf(b.Y, 0) && !math.IsInf(b.Width, 0) && !math.IsInf(b.Height, 0) && b.X >= 0 && b.Y >= 0 && b.Width >= 1 && b.Height >= 1 && b.X+b.Width <= 32768 && b.Y+b.Height <= 32768
}
func routeOK(route string) bool {
	if route == "" || len(route) > 512 || strings.HasPrefix(route, "/") || strings.Contains(route, "..") || route == "s" || strings.HasPrefix(route, "s/") {
		return false
	}
	for _, b := range []byte(route) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("/_-.~%:=&?+,@", rune(b))) {
			return false
		}
	}
	first := strings.SplitN(route, "/", 2)[0]
	module := strings.SplitN(first, "?", 2)[0]
	if strings.Contains(first, "%") {
		return false
	}
	switch module {
	case "bar", "tray", "room", "snip":
		return false
	}
	return true
}

type leaseKey struct{}

func leased(ctx context.Context, c bridge.Caller) context.Context {
	return context.WithValue(ctx, leaseKey{}, c.Valid)
}
func leaseValid(ctx context.Context) bool {
	if err := ctx.Err(); err != nil {
		return false
	}
	if check, ok := ctx.Value(leaseKey{}).(func() bool); ok {
		return check()
	}
	return true
}
func (s *Service) lock(ctx context.Context) (func(), error) {
	select {
	case s.action <- struct{}{}:
		return func() { <-s.action }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (s *Service) put(p pair) { s.mu.Lock(); s.pairs[p.Host] = p; s.mu.Unlock() }
func (s *Service) get(host string) (pair, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.pairs[host]
	return p, ok
}
func (s *Service) forget(host string) { s.mu.Lock(); delete(s.pairs, host); s.mu.Unlock() }
func (s *Service) pairFor(c bridge.Caller) (pair, error) {
	if err := local(c); err != nil {
		return pair{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.pairs {
		if p.Host == c.Label() || p.Child == c.Label() {
			return p, nil
		}
	}
	return pair{}, errors.New("No pane belongs to this document")
}
func hostOnly(c bridge.Caller, p pair) error {
	if c.Label() != p.Host {
		return errors.New("This pane action belongs to its host")
	}
	return nil
}
func detached(p pair) (string, error) {
	switch p.Mode {
	case bridge.Side:
		return companion(p.Host), nil
	case bridge.Primary:
		return p.Host, nil
	default:
		return "", errors.New("Detach a pane first")
	}
}
func (s *Service) state(ctx context.Context, p pair) bridge.PaneState {
	value := bridge.PaneState{Host: p.Host, Child: p.Child, Mode: p.Mode, AlwaysOnTop: p.Mode != bridge.Attached && p.AlwaysOnTop, Visible: p.Mode != bridge.Attached || p.Visible}
	if label, err := detached(p); err == nil && s.native != nil {
		if snapshot, err := s.native.Snapshot(ctx, label); err == nil {
			value.Fullscreen = snapshot.Fullscreen
		}
	}
	return value
}
func (s *Service) emit(ctx context.Context, p pair) bridge.PaneState {
	value := s.state(ctx, p)
	if events := s.eventRouter(); events != nil {
		_ = events.PaneState(ctx, p.Host, &value)
	}
	return value
}
func (s *Service) layout(ctx context.Context, p pair) error {
	if s.native == nil {
		return bridge.ErrUnavailable
	}
	return s.native.Layout(ctx, ChildLayout{Host: p.Host, Mode: p.Mode, Bounds: p.Bounds, Visible: p.Visible})
}
func (s *Service) PaneOpen(ctx context.Context, c bridge.Caller, a bridge.PaneOpenArgs) (bridge.PaneState, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return bridge.PaneState{}, err
	}
	defer unlock()
	ctx = leased(ctx, c)
	if err := local(c); err != nil {
		return bridge.PaneState{}, err
	}
	if !hostLabel(c.Label()) || c.WindowLabel() != c.Label() {
		return bridge.PaneState{}, errors.New("Only a normal Otto host can open a pane")
	}
	if !validBounds(a.Bounds) {
		return bridge.PaneState{}, errors.New("Invalid pane bounds")
	}
	if !routeOK(a.Route) {
		return bridge.PaneState{}, errors.New("Invalid pane route")
	}
	if existing, ok := s.get(c.Label()); ok {
		return s.state(ctx, existing), nil
	}
	if s.native == nil {
		return bridge.PaneState{}, bridge.ErrUnavailable
	}
	p := pair{Host: c.Label(), Child: "otto-pane-" + c.Label(), Mode: bridge.Attached, Bounds: a.Bounds, Visible: true}
	s.put(p)
	if err := s.native.CreateChild(ctx, ChildSpec{Host: p.Host, Child: p.Child, Route: a.Route, Bounds: a.Bounds}); err != nil {
		s.forget(p.Host)
		return bridge.PaneState{}, err
	}
	return s.emit(ctx, p), nil
}
func (s *Service) PaneLayout(ctx context.Context, c bridge.Caller, a bridge.PaneLayoutArgs) error {
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	ctx = leased(ctx, c)
	p, err := s.pairFor(c)
	if err != nil {
		return err
	}
	if err := hostOnly(c, p); err != nil {
		return err
	}
	if !validBounds(a.Bounds) {
		return errors.New("Invalid pane bounds")
	}
	changed := p.Visible != a.Visible
	p.Bounds = a.Bounds
	p.Visible = a.Visible
	if p.Mode == bridge.Attached {
		if err := s.layout(ctx, p); err != nil {
			return err
		}
	}
	s.put(p)
	if changed {
		s.emit(ctx, p)
	}
	return nil
}
func (s *Service) PaneState(ctx context.Context, c bridge.Caller) (*bridge.PaneState, error) {
	if err := local(c); err != nil {
		return nil, err
	}
	p, err := s.pairFor(c)
	if err != nil {
		if hostLabel(c.Label()) {
			return nil, nil
		}
		return nil, errors.New("Not a pane owner")
	}
	value := s.state(leased(ctx, c), p)
	return &value, nil
}
func (s *Service) PaneToHost(ctx context.Context, c bridge.Caller, message json.RawMessage) error {
	p, err := s.pairFor(c)
	if err != nil {
		return err
	}
	if c.Label() != p.Child {
		return errors.New("Invalid pane guest message")
	}
	events := s.eventRouter()
	if events == nil {
		return bridge.ErrUnavailable
	}
	return events.PaneToHost(ctx, c, message)
}
func (s *Service) PaneToGuest(ctx context.Context, c bridge.Caller, message json.RawMessage) error {
	p, err := s.pairFor(c)
	if err != nil {
		return err
	}
	if err := hostOnly(c, p); err != nil {
		return err
	}
	events := s.eventRouter()
	if events == nil {
		return bridge.ErrUnavailable
	}
	return events.PaneToGuest(ctx, c, message)
}
func (s *Service) returnPair(ctx context.Context, p *pair) error {
	if s.native == nil {
		return bridge.ErrUnavailable
	}
	if p.Mode == bridge.Attached {
		layoutErr := s.layout(ctx, *p)
		closeErr := s.native.DestroyCompanion(ctx, p.Host)
		if layoutErr != nil {
			return layoutErr
		}
		return closeErr
	}
	if err := s.native.WindowAction(ctx, companion(p.Host), "fullscreen-off", nil); err != nil {
		return err
	}
	if err := s.native.Reparent(ctx, p.Host, p.Host); err != nil {
		return err
	}
	if p.Saved != nil {
		if err := s.native.RestoreHost(ctx, p.Host, *p.Saved); err != nil {
			_ = s.native.Reparent(ctx, p.Host, companion(p.Host))
			return err
		}
	}
	p.Mode = bridge.Attached
	p.AlwaysOnTop = false
	p.Saved = nil
	s.put(*p)
	layoutErr := s.layout(ctx, *p)
	closeErr := s.native.DestroyCompanion(ctx, p.Host)
	s.emit(ctx, *p)
	if layoutErr != nil {
		return layoutErr
	}
	return closeErr
}
func (s *Service) PaneDetach(ctx context.Context, c bridge.Caller, mode bridge.PaneMode) (bridge.PaneState, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return bridge.PaneState{}, err
	}
	defer unlock()
	ctx = leased(ctx, c)
	p, err := s.pairFor(c)
	if err != nil {
		return bridge.PaneState{}, err
	}
	if mode == bridge.Attached {
		return bridge.PaneState{}, errors.New("Choose side or primary pane")
	}
	if p.Mode == mode {
		return s.state(ctx, p), nil
	}
	if p.Mode != bridge.Attached {
		return bridge.PaneState{}, errors.New("Return the detached pane first")
	}
	if s.native == nil {
		return bridge.PaneState{}, bridge.ErrUnavailable
	}
	saved, err := s.native.Snapshot(ctx, p.Host)
	if err != nil {
		return bridge.PaneState{}, err
	}
	p.Mode = mode
	p.Saved = &saved
	s.put(p)
	if err := s.native.CreateCompanion(ctx, p.Host); err != nil {
		p.Mode = bridge.Attached
		p.Saved = nil
		s.put(p)
		return bridge.PaneState{}, err
	}
	transition := func() error {
		if err := s.native.Reparent(ctx, p.Host, companion(p.Host)); err != nil {
			return err
		}
		scale := saved.Scale
		if scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) {
			return errors.New("Invalid window scale")
		}
		if mode == bridge.Primary {
			if err := s.native.Fit(ctx, companion(p.Host), saved.Frame); err != nil {
				return err
			}
			if err := s.native.PreparePrimary(ctx, p.Host); err != nil {
				return err
			}
			current, err := s.native.Snapshot(ctx, p.Host)
			if err != nil {
				return err
			}
			frame := Frame{X: saved.Frame.X + 48/scale, Y: saved.Frame.Y + 48/scale, Width: 900 * current.Scale / scale, Height: 680 * current.Scale / scale}
			if err := s.native.Fit(ctx, p.Host, frame); err != nil {
				return err
			}
		} else {
			frame := Frame{X: saved.Frame.X + 48/scale, Y: saved.Frame.Y + 48/scale, Width: 900, Height: 680}
			if err := s.native.Fit(ctx, companion(p.Host), frame); err != nil {
				return err
			}
		}
		if err := s.layout(ctx, p); err != nil {
			return err
		}
		if err := s.native.Show(ctx, companion(p.Host)); err != nil {
			return err
		}
		target := p.Child
		if mode == bridge.Primary {
			target = p.Host
		}
		return s.native.Focus(ctx, target)
	}
	if err := transition(); err != nil {
		recovery := s.returnPair(ctx, &p)
		if recovery != nil {
			return bridge.PaneState{}, fmt.Errorf("%v; return failed: %v", err, recovery)
		}
		return bridge.PaneState{}, err
	}
	s.put(p)
	return s.emit(ctx, p), nil
}
func (s *Service) PaneReturn(ctx context.Context, c bridge.Caller) (bridge.PaneState, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return bridge.PaneState{}, err
	}
	defer unlock()
	ctx = leased(ctx, c)
	p, err := s.pairFor(c)
	if err != nil {
		return bridge.PaneState{}, err
	}
	if err := s.returnPair(ctx, &p); err != nil {
		return bridge.PaneState{}, err
	}
	return s.state(ctx, p), nil
}
func (s *Service) PaneFocus(ctx context.Context, c bridge.Caller, mode bridge.PaneMode) error {
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	p, err := s.pairFor(c)
	if err != nil {
		return err
	}
	target := ""
	switch mode {
	case bridge.Side:
		target = p.Child
	case bridge.Primary:
		target = p.Host
	default:
		return errors.New("Choose side or primary pane")
	}
	if s.native == nil {
		return bridge.ErrUnavailable
	}
	return s.native.Focus(leased(ctx, c), target)
}
func (s *Service) PaneMonitors(ctx context.Context, c bridge.Caller) ([]bridge.PaneMonitor, error) {
	p, err := s.pairFor(c)
	if err != nil {
		return nil, err
	}
	if s.native == nil {
		return nil, bridge.ErrUnavailable
	}
	label, err := detached(p)
	if err != nil {
		label = p.Host
	}
	return s.native.Monitors(leased(ctx, c), label)
}
func (s *Service) PaneWindowAction(ctx context.Context, c bridge.Caller, a bridge.PaneActionArgs) (bridge.PaneState, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return bridge.PaneState{}, err
	}
	defer unlock()
	ctx = leased(ctx, c)
	p, err := s.pairFor(c)
	if err != nil {
		return bridge.PaneState{}, err
	}
	label, err := detached(p)
	if err != nil {
		return bridge.PaneState{}, err
	}
	if s.native == nil {
		return bridge.PaneState{}, bridge.ErrUnavailable
	}
	switch a.Action {
	case "toggle-top":
		next := !p.AlwaysOnTop
		action := "top-off"
		if next {
			action = "top-on"
		}
		if err := s.native.WindowAction(ctx, label, action, nil); err != nil {
			return bridge.PaneState{}, err
		}
		p.AlwaysOnTop = next
		s.put(p)
	case "toggle-fullscreen", "maximize", "move-display":
		if err := s.native.WindowAction(ctx, label, a.Action, a.Monitor); err != nil {
			return bridge.PaneState{}, err
		}
	default:
		return bridge.PaneState{}, errors.New("Unknown pane window action")
	}
	return s.emit(ctx, p), nil
}
func (s *Service) PaneClose(ctx context.Context, c bridge.Caller) error {
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	ctx = leased(ctx, c)
	p, err := s.pairFor(c)
	if err != nil {
		return err
	}
	if err := hostOnly(c, p); err != nil {
		return err
	}
	if err := s.returnPair(ctx, &p); err != nil {
		return err
	}
	if err := s.native.CloseChild(ctx, p.Host); err != nil {
		return err
	}
	s.forget(p.Host)
	events := s.eventRouter()
	if events == nil {
		return bridge.ErrUnavailable
	}
	emitErr := events.PaneState(ctx, p.Host, nil)
	events.RemovePaneOwner(p.Host)
	return emitErr
}
func (s *Service) OriginalFrame(host string) (WindowSnapshot, bool) {
	p, ok := s.get(host)
	if !ok || p.Saved == nil {
		return WindowSnapshot{}, false
	}
	return *p.Saved, true
}

// Native callbacks never wait for the action gate on AppKit's event thread.
func (s *Service) InterceptClose(label string, quitting bool) bool {
	if quitting {
		return false
	}
	s.mu.RLock()
	host := ""
	for _, p := range s.pairs {
		if p.Mode != bridge.Attached && (p.Host == label || companion(p.Host) == label) {
			host = p.Host
			break
		}
	}
	s.mu.RUnlock()
	if host == "" {
		return false
	}
	go func() {
		ctx := context.Background()
		unlock, err := s.lock(ctx)
		if err != nil {
			return
		}
		defer unlock()
		if p, ok := s.get(host); ok {
			_ = s.returnPair(ctx, &p)
		}
	}()
	return true
}
func (s *Service) Resized(label string) {
	s.mu.RLock()
	host := ""
	for _, p := range s.pairs {
		if p.Host == label || companion(p.Host) == label {
			host = p.Host
			break
		}
	}
	s.mu.RUnlock()
	if host == "" {
		return
	}
	go func() {
		ctx := context.Background()
		unlock, err := s.lock(ctx)
		if err != nil {
			return
		}
		defer unlock()
		if p, ok := s.get(host); ok {
			_ = s.layout(ctx, p)
			s.emit(ctx, p)
		}
	}()
}
func (s *Service) Destroyed(host string) {
	s.forget(host)
	if events := s.eventRouter(); events != nil {
		events.RemovePaneOwner(host)
	}
	if s.native != nil {
		go func() {
			_ = s.native.CloseChild(context.Background(), host)
			_ = s.native.DestroyCompanion(context.Background(), host)
		}()
	}
}
