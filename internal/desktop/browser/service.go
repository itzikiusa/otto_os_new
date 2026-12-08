// Package browser owns the source eleven native browser-tab operations. The
// Native dependency must implement actual WK child views; no browser or iframe
// fallback can stand in for this interface's effects.
package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/desktop/bridge"
	"time"
)

type Operation string

const (
	Open      Operation = "open"
	Bounds    Operation = "bounds"
	Navigate  Operation = "navigate"
	Reload    Operation = "reload"
	Show      Operation = "show"
	Hide      Operation = "hide"
	HideAll   Operation = "hide-all"
	CloseTab  Operation = "close"
	CloseAll  Operation = "close-all"
	Devtools  Operation = "devtools"
	ClearData Operation = "clear-data"
)

type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}
type Command struct {
	Operation Operation `json:"operation"`
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	Rect      Rect      `json:"rect"`
}
type EvalResult struct {
	Value string
	Err   error
}
type PendingEval struct {
	Result <-chan EvalResult
	Cancel func()
}
type Native interface {
	Has(context.Context, bridge.Caller, string) (bool, error)
	Execute(context.Context, bridge.Caller, Command) error
	Evaluate(context.Context, bridge.Caller, string, string) (PendingEval, error)
}

const EvalTimeout = 5 * time.Second

type Service struct {
	native      Native
	evalTimeout time.Duration
}

func New(native Native) *Service { return &Service{native: native, evalTimeout: EvalTimeout} }
func (s *Service) authorize(ctx context.Context, c bridge.Caller) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !c.Valid() {
		return bridge.ErrUnauthorized
	}
	if s.native == nil {
		return bridge.ErrUnavailable
	}
	return nil
}
func (s *Service) execute(ctx context.Context, c bridge.Caller, command Command, missingOK bool) error {
	if err := s.authorize(ctx, c); err != nil {
		return err
	}
	if missingOK {
		exists, err := s.native.Has(ctx, c, command.ID)
		if err != nil {
			return err
		}
		if !exists {
			return nil
		}
	}
	return s.native.Execute(ctx, c, command)
}
func (s *Service) BrowserOpen(ctx context.Context, c bridge.Caller, a bridge.BrowserOpenArgs) error {
	if err := s.authorize(ctx, c); err != nil {
		return err
	}
	url, err := ParseURL(a.URL)
	if err != nil {
		return err
	}
	return s.native.Execute(ctx, c, Command{Operation: Open, ID: a.ID, URL: url, Rect: Rect{a.X, a.Y, max(a.Width, 1), max(a.Height, 1)}})
}
func (s *Service) BrowserBounds(ctx context.Context, c bridge.Caller, a bridge.BrowserBoundsArgs) error {
	return s.execute(ctx, c, Command{Operation: Bounds, ID: a.ID, Rect: Rect{a.X, a.Y, max(a.Width, 1), max(a.Height, 1)}}, true)
}
func (s *Service) BrowserNavigate(ctx context.Context, c bridge.Caller, a bridge.BrowserNavigateArgs) error {
	if err := s.authorize(ctx, c); err != nil {
		return err
	}
	exists, err := s.native.Has(ctx, c, a.ID)
	if err != nil || !exists {
		return err
	}
	url, err := ParseURL(a.URL)
	if err != nil {
		return err
	}
	return s.native.Execute(ctx, c, Command{Operation: Navigate, ID: a.ID, URL: url})
}
func (s *Service) BrowserEval(ctx context.Context, c bridge.Caller, a bridge.BrowserEvalArgs) (string, error) {
	if err := s.authorize(ctx, c); err != nil {
		return "", err
	}
	exists, err := s.native.Has(ctx, c, a.ID)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", fmt.Errorf("no live webview for tab %s", a.ID)
	}
	pending, err := s.native.Evaluate(ctx, c, a.ID, a.JS)
	if err != nil {
		return "", err
	}
	if pending.Cancel != nil {
		defer pending.Cancel()
	}
	timer := time.NewTimer(s.evalTimeout)
	defer timer.Stop()
	select {
	case result, ok := <-pending.Result:
		if !ok {
			return "", errors.New("eval callback never fired")
		}
		return result.Value, result.Err
	case <-timer.C:
		return "", fmt.Errorf("eval timed out after %d ms", s.evalTimeout.Milliseconds())
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
func (s *Service) BrowserReload(ctx context.Context, c bridge.Caller, id string) error {
	return s.execute(ctx, c, Command{Operation: Reload, ID: id}, true)
}
func (s *Service) BrowserShow(ctx context.Context, c bridge.Caller, id string) error {
	return s.execute(ctx, c, Command{Operation: Show, ID: id}, true)
}
func (s *Service) BrowserHide(ctx context.Context, c bridge.Caller, id string) error {
	return s.execute(ctx, c, Command{Operation: Hide, ID: id}, true)
}
func (s *Service) BrowserClose(ctx context.Context, c bridge.Caller, id string) error {
	return s.execute(ctx, c, Command{Operation: CloseTab, ID: id}, true)
}
func (s *Service) BrowserDevtools(ctx context.Context, c bridge.Caller, id string) error {
	return s.execute(ctx, c, Command{Operation: Devtools, ID: id}, true)
}
func (s *Service) BrowserHideAll(ctx context.Context, c bridge.Caller) error {
	return s.execute(ctx, c, Command{Operation: HideAll}, false)
}
func (s *Service) BrowserCloseAll(ctx context.Context, c bridge.Caller) error {
	return s.execute(ctx, c, Command{Operation: CloseAll}, false)
}
func (s *Service) BrowserClearData(ctx context.Context, c bridge.Caller) error {
	return s.execute(ctx, c, Command{Operation: ClearData}, false)
}

var _ bridge.BrowserService = (*Service)(nil)

func (s *Service) BrowserSurfaceBegin(ctx context.Context, c bridge.Caller, args bridge.BrowserSurfaceBeginArgs) (bridge.BrowserSurfaceBeginReceipt, error) {
	if err := s.authorize(ctx, c); err != nil {
		return bridge.BrowserSurfaceBeginReceipt{}, err
	}
	presentations, ok := s.native.(bridge.BrowserPresentationService)
	if !ok {
		return bridge.BrowserSurfaceBeginReceipt{}, bridge.ErrUnavailable
	}
	return presentations.BrowserSurfaceBegin(ctx, c, args)
}

var _ bridge.BrowserPresentationService = (*Service)(nil)

func (s *Service) BrowserSurfaceTransition(ctx context.Context, c bridge.Caller, args bridge.BrowserSurfaceTransitionArgs) (bridge.BrowserSurfaceTransitionReceipt, error) {
	if err := s.authorize(ctx, c); err != nil {
		return bridge.BrowserSurfaceTransitionReceipt{}, err
	}
	operations, ok := s.native.(bridge.BrowserSurfaceService)
	if !ok {
		return bridge.BrowserSurfaceTransitionReceipt{}, bridge.ErrUnavailable
	}
	return operations.BrowserSurfaceTransition(ctx, c, args)
}
func (s *Service) BrowserSurfaceCommand(ctx context.Context, c bridge.Caller, args bridge.BrowserSurfaceCommandArgs) (json.RawMessage, error) {
	if err := s.authorize(ctx, c); err != nil {
		return nil, err
	}
	operations, ok := s.native.(bridge.BrowserSurfaceService)
	if !ok {
		return nil, bridge.ErrUnavailable
	}
	return operations.BrowserSurfaceCommand(ctx, c, args)
}

var _ bridge.BrowserSurfaceService = (*Service)(nil)
