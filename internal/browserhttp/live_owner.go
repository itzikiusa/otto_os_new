package browserhttp

import (
	"context"
	"errors"
	"otto/internal/browserlive"
	"otto/internal/events"
	"otto/internal/settings"
	"otto/internal/state"
	"sync"
)

type LiveViewer interface {
	Recv(context.Context) (browserlive.ViewerOut, bool)
	Handle(context.Context, browserlive.ClientMsg)
	SetCanDrive(bool)
	Close()
}
type LiveSession interface {
	Info() browserlive.LiveSessionInfo
	IsLive() bool
	Controller() browserlive.ControllerKind
	Navigate(context.Context, browserlive.NavAction, *string) error
	Control(string, browserlive.ControlAction) bool
	Screenshot(context.Context, browserlive.ScreenshotRequest) (browserlive.Screenshot, error)
	Attach(string, bool) (LiveViewer, error)
}
type LiveRuntime interface {
	Settings() browserlive.LiveSettings
	SetSettings(browserlive.LiveSettings)
	Status() browserlive.LiveStatus
	StartInstall(browserlive.ChromeBuild) (browserlive.InstallJob, error)
	Session(string) LiveSession
	SessionsIn(string) []LiveSession
	Open(context.Context, browserlive.OpenParams) (LiveSession, bool, error)
	Close(context.Context, string, string) bool
	Shutdown(context.Context) error
}
type LiveProvider interface {
	Runtime(context.Context) (LiveRuntime, error)
	IfStarted() LiveRuntime
}

type concreteLiveRuntime struct{ runtime *browserlive.LiveRuntime }
type concreteLiveSession struct{ session *browserlive.LiveSession }

func (r *concreteLiveRuntime) Settings() browserlive.LiveSettings     { return r.runtime.Settings() }
func (r *concreteLiveRuntime) SetSettings(s browserlive.LiveSettings) { r.runtime.SetSettings(s) }
func (r *concreteLiveRuntime) Status() browserlive.LiveStatus         { return r.runtime.Status() }
func (r *concreteLiveRuntime) StartInstall(b browserlive.ChromeBuild) (browserlive.InstallJob, error) {
	return r.runtime.StartInstall(b)
}
func (r *concreteLiveRuntime) Session(id string) LiveSession {
	if s := r.runtime.Session(id); s != nil {
		return &concreteLiveSession{s}
	}
	return nil
}
func (r *concreteLiveRuntime) SessionsIn(w string) []LiveSession {
	sessions := r.runtime.SessionsIn(w)
	out := make([]LiveSession, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, &concreteLiveSession{s})
	}
	return out
}
func (r *concreteLiveRuntime) Open(ctx context.Context, p browserlive.OpenParams) (LiveSession, bool, error) {
	s, created, e := r.runtime.Open(ctx, p)
	if e != nil {
		return nil, false, e
	}
	return &concreteLiveSession{s}, created, nil
}
func (r *concreteLiveRuntime) Close(ctx context.Context, id, reason string) bool {
	return r.runtime.Close(ctx, id, reason)
}
func (r *concreteLiveRuntime) Shutdown(ctx context.Context) error     { return r.runtime.Shutdown(ctx) }
func (s *concreteLiveSession) Info() browserlive.LiveSessionInfo      { return s.session.Info() }
func (s *concreteLiveSession) IsLive() bool                           { return s.session.IsLive() }
func (s *concreteLiveSession) Controller() browserlive.ControllerKind { return s.session.Controller() }
func (s *concreteLiveSession) Navigate(ctx context.Context, a browserlive.NavAction, u *string) error {
	return s.session.Navigate(ctx, a, u)
}
func (s *concreteLiveSession) Control(user string, a browserlive.ControlAction) bool {
	return s.session.Control(user, a)
}
func (s *concreteLiveSession) Screenshot(ctx context.Context, r browserlive.ScreenshotRequest) (browserlive.Screenshot, error) {
	return s.session.Screenshot(ctx, r)
}
func (s *concreteLiveSession) Attach(user string, drive bool) (LiveViewer, error) {
	return s.session.Attach(user, drive)
}

type LiveOwnerOptions struct {
	Store     *state.Store
	Events    *events.Bus
	Approvals LiveApprovals
	Runtime   browserlive.RuntimeOptions
}

// LiveRuntimeOwner owns one lazily initialized daemon runtime, independent of
// an HTTP request's lifetime. Listing or reading absent sessions never starts it.
type LiveRuntimeOwner struct {
	mu      sync.Mutex
	options LiveOwnerOptions
	runtime *concreteLiveRuntime
	closed  bool
}

func NewLiveRuntimeOwner(o LiveOwnerOptions) (*LiveRuntimeOwner, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Events == nil {
		return nil, errors.New("live runtime owner requires actual state and event bus")
	}
	return &LiveRuntimeOwner{options: o}, nil
}
func (o *LiveRuntimeOwner) Runtime(ctx context.Context) (LiveRuntime, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil, errors.New("live runtime owner is closed")
	}
	if o.runtime == nil {
		stored, _ := settings.New(o.options.Store).Get(ctx, browserlive.SettingsKey)
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		hooks, e := NewServerLiveHooks(LiveHooksOptions{Store: o.options.Store, Events: o.options.Events, Approvals: o.options.Approvals})
		if e != nil {
			return nil, e
		}
		options := o.options.Runtime
		options.Settings = browserlive.LiveSettingsFromStored(stored)
		options.Hooks = hooks
		o.runtime = &concreteLiveRuntime{browserlive.NewLiveRuntime(options)}
	}
	return o.runtime, nil
}
func (o *LiveRuntimeOwner) IfStarted() LiveRuntime {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.runtime == nil {
		return nil
	}
	return o.runtime
}
func (o *LiveRuntimeOwner) CloseTab(ctx context.Context, id, reason string) error {
	if rt := o.IfStarted(); rt != nil {
		rt.Close(ctx, id, reason)
	}
	return nil
}
func (o *LiveRuntimeOwner) Shutdown(ctx context.Context) error {
	o.mu.Lock()
	o.closed = true
	rt := o.runtime
	o.mu.Unlock()
	if rt != nil {
		return rt.Shutdown(ctx)
	}
	return nil
}
