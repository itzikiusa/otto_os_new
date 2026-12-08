package browserhttp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/browser"
	"otto/internal/browserlive"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/settings"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func liveAssert(t *testing.T, ok bool, v ...any) {
	t.Helper()
	if !ok {
		t.Fatal(v...)
	}
}
func TestLiveSourceViewerGrants(t *testing.T) {
	for _, c := range []struct {
		restricted, visible bool
		cap                 access.Capability
		editor              bool
		want                ViewerGrant
	}{{true, true, access.Admin, true, ViewerDenied}, {false, false, access.Admin, true, ViewerDenied}, {false, true, access.None, true, ViewerDenied}, {false, true, access.View, true, ViewerWatch}, {false, true, access.Edit, false, ViewerWatch}, {false, true, access.Edit, true, ViewerDrive}, {false, true, access.Admin, true, ViewerDrive}} {
		liveAssert(t, ViewerGrantFor(c.restricted, c.visible, c.cap, c.editor) == c.want, c)
	}
}
func TestLiveSourceErrorContract(t *testing.T) {
	for _, c := range []struct {
		kind   browserlive.LiveErrorKind
		status int
		code   string
	}{{browserlive.LiveNotInstalled, 409, "engine_not_installed"}, {browserlive.LiveTooMany, 429, "too_many_sessions"}, {browserlive.LiveNotFound, 404, "not_found"}, {browserlive.LiveBlocked, 400, "blocked"}, {browserlive.LiveEngine, 502, "engine_unavailable"}, {browserlive.LiveUnsupported, 400, "unsupported_platform"}, {browserlive.LiveAgentPaused, 409, "agent_paused"}, {browserlive.LiveInvalid, 400, "invalid"}, {browserlive.LiveConflict, 409, "conflict"}, {browserlive.LiveTimeout, 502, "timeout"}} {
		status, p := LiveHTTPProblem(&browserlive.LiveError{Kind: c.kind, Message: "x", Limit: 6})
		liveAssert(t, status == c.status && p.Code == c.code, status, p)
	}
}

type liveFakeViewer struct {
	out    chan browserlive.ViewerOut
	in     chan browserlive.ClientMsg
	drive  chan bool
	closed chan struct{}
	hold   <-chan struct{}
	once   sync.Once
}

func (v *liveFakeViewer) Recv(ctx context.Context) (browserlive.ViewerOut, bool) {
	select {
	case m, ok := <-v.out:
		return m, ok
	case <-ctx.Done():
		return browserlive.ViewerOut{}, false
	}
}
func (v *liveFakeViewer) Handle(ctx context.Context, m browserlive.ClientMsg) {
	select {
	case v.in <- m:
	case <-ctx.Done():
		return
	}
	if m.Type != "ack" && v.hold != nil {
		select {
		case <-v.hold:
		case <-ctx.Done():
		}
	}
}
func (v *liveFakeViewer) SetCanDrive(b bool) { v.drive <- b }
func (v *liveFakeViewer) Close()             { v.once.Do(func() { close(v.closed) }) }

type liveFakeSession struct {
	info       browserlive.LiveSessionInfo
	live       bool
	controller browserlive.ControllerKind
	navs       int
	control    browserlive.ControlAction
	shot       browserlive.Screenshot
	viewer     *liveFakeViewer
}

func (s *liveFakeSession) Info() browserlive.LiveSessionInfo      { return s.info }
func (s *liveFakeSession) IsLive() bool                           { return s.live }
func (s *liveFakeSession) Controller() browserlive.ControllerKind { return s.controller }
func (s *liveFakeSession) Navigate(ctx context.Context, a browserlive.NavAction, u *string) error {
	s.navs++
	if u != nil {
		s.info.URL = *u
	}
	return nil
}
func (s *liveFakeSession) Control(user string, a browserlive.ControlAction) bool {
	s.control = a
	return true
}
func (s *liveFakeSession) Screenshot(context.Context, browserlive.ScreenshotRequest) (browserlive.Screenshot, error) {
	return s.shot, nil
}
func (s *liveFakeSession) Attach(user string, drive bool) (LiveViewer, error) {
	if s.viewer == nil {
		s.viewer = &liveFakeViewer{out: make(chan browserlive.ViewerOut, 64), in: make(chan browserlive.ClientMsg, 256), drive: make(chan bool, 8), closed: make(chan struct{})}
	}
	return s.viewer, nil
}

type liveFakeRuntime struct {
	settings browserlive.LiveSettings
	sessions map[string]*liveFakeSession
	opened   []browserlive.OpenParams
	job      browserlive.InstallJob
}

func (r *liveFakeRuntime) Settings() browserlive.LiveSettings     { return r.settings }
func (r *liveFakeRuntime) SetSettings(s browserlive.LiveSettings) { r.settings = s }
func (r *liveFakeRuntime) Status() browserlive.LiveStatus {
	return browserlive.LiveStatus{Settings: r.settings}
}
func (r *liveFakeRuntime) StartInstall(b browserlive.ChromeBuild) (browserlive.InstallJob, error) {
	j := r.job
	j.Build = b
	return j, nil
}
func (r *liveFakeRuntime) Session(id string) LiveSession {
	if s := r.sessions[id]; s != nil {
		return s
	}
	return nil
}
func (r *liveFakeRuntime) SessionsIn(w string) []LiveSession {
	out := []LiveSession{}
	for _, s := range r.sessions {
		if s.info.WorkspaceID == w {
			out = append(out, s)
		}
	}
	return out
}
func (r *liveFakeRuntime) Open(ctx context.Context, p browserlive.OpenParams) (LiveSession, bool, error) {
	r.opened = append(r.opened, p)
	if s := r.sessions[p.TabID]; s != nil && s.live && s.info.OwnerID == p.OwnerID {
		return s, false, nil
	}
	s := &liveFakeSession{live: true, info: browserlive.LiveSessionInfo{TabID: p.TabID, WorkspaceID: p.WorkspaceID, OwnerID: p.OwnerID, Profile: p.Profile, Viewport: p.Viewport}}
	r.sessions[p.TabID] = s
	return s, true, nil
}
func (r *liveFakeRuntime) Close(ctx context.Context, id, reason string) bool {
	_, ok := r.sessions[id]
	delete(r.sessions, id)
	return ok
}
func (r *liveFakeRuntime) Shutdown(context.Context) error { return nil }

type liveFakeProvider struct {
	r       *liveFakeRuntime
	started bool
}

func (p *liveFakeProvider) Runtime(context.Context) (LiveRuntime, error) {
	p.started = true
	return p.r, nil
}
func (p *liveFakeProvider) IfStarted() LiveRuntime {
	if p.started {
		return p.r
	}
	return nil
}

type liveFixture struct {
	h        *LiveHandler
	store    *state.Store
	bus      *events.Bus
	actor    *auth.Context
	provider *liveFakeProvider
	tabs     *browser.TabsRepo
}

func newLiveFixture(t *testing.T) liveFixture {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	liveAssert(t, e == nil, e)
	t.Cleanup(func() { s.Close() })
	bus, e := events.NewBus(64)
	liveAssert(t, e == nil, e)
	t.Cleanup(func() { bus.Close() })
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('root','root','fixture','Root',1,'2026-01-01T00:00:00Z'),('member','member','fixture','Member',0,'2026-01-01T00:00:00Z'),('other','other','fixture','Other',0,'2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','W','/fixture','2026-01-01T00:00:00Z'),('w2','W2','/fixture2','2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','member','viewer')`} {
		_, e = s.Writer.Exec(q)
		liveAssert(t, e == nil, e)
	}
	actor := &auth.Context{EffectiveUser: identity.User{ID: "root", IsRoot: true}}
	p := &liveFakeProvider{r: &liveFakeRuntime{settings: browserlive.DefaultLiveSettings(), sessions: map[string]*liveFakeSession{}, job: browserlive.InstallJob{State: browserlive.InstallDownloading, Version: "123"}}}
	h, e := NewLiveRoutes(LiveOptions{Store: s, Events: bus, Resolve: func(*http.Request) (auth.Context, error) { return *actor, nil }, Policy: &testPolicy{store: s}, Authenticator: auth.New(s), Runtime: p})
	liveAssert(t, e == nil, e)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = h.Close(ctx)
	})
	tabs, e := browser.NewTabsRepo(s)
	liveAssert(t, e == nil, e)
	return liveFixture{h, s, bus, actor, p, tabs}
}
func liveCall(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func liveTab(t *testing.T, f liveFixture, wid string) browser.Tab {
	v, e := f.tabs.Create(context.Background(), browser.NewTab{WorkspaceID: wid, URL: "https://8.8.8.8/"})
	liveAssert(t, e == nil, e)
	return v
}
func TestLiveRoutesLazyPrivateAxesAndStoredURL(t *testing.T) {
	f := newLiveFixture(t)
	w := liveCall(f.h, "GET", "/api/v1/workspaces/w/browser/live", "")
	liveAssert(t, w.Code == 200 && w.Body.String() == "[]" && !f.provider.started, w.Code, w.Body.String())
	tab := liveTab(t, f, "w")
	path := "/api/v1/browser/tabs/" + tab.ID + "/live"
	w = liveCall(f.h, "POST", path, `{"viewport":{"width":800,"height":600}}`)
	liveAssert(t, w.Code == 200, w.Code, w.Body.String())
	p := f.provider.r.opened[0]
	liveAssert(t, p.Profile == browserlive.EphemeralProfile && p.Viewport.DeviceScaleFactor == 1 && p.URL != nil && *p.URL == "https://8.8.8.8/", p)
	liveAssert(t, f.provider.r.sessions[tab.ID] != nil)
	updated, _, e := f.tabs.Get(context.Background(), tab.ID)
	liveAssert(t, e == nil && updated.Mode == "live", updated, e)
	w = liveCall(f.h, "POST", path, `{}`)
	liveAssert(t, w.Code == 200, w.Code, w.Body.String())
	liveAssert(t, f.provider.r.opened[1].URL == nil, "reattach navigated")
	f.actor.EffectiveUser = identity.User{ID: "member"}
	e = access.NewGrantsRepo(f.store).SetGrants(context.Background(), "member", []access.Grant{{Feature: access.Browser, Capability: access.Edit}})
	liveAssert(t, e == nil, e)
	w = liveCall(f.h, "GET", path, "")
	liveAssert(t, w.Code == 404, w.Code, w.Body.String())
	w = liveCall(f.h, "POST", path+"/screenshot", `{}`)
	liveAssert(t, w.Code == 403, w.Code, w.Body.String())
	_, e = f.store.Writer.Exec(`UPDATE workspace_members SET role='admin' WHERE user_id='member'`)
	liveAssert(t, e == nil, e)
	w = liveCall(f.h, "GET", path, "")
	liveAssert(t, w.Code == 200, w.Code, w.Body.String())
}
func TestLiveRoutesPayloadNavigationScreenshotAndSettings(t *testing.T) {
	f := newLiveFixture(t)
	tab := liveTab(t, f, "w")
	path := "/api/v1/browser/tabs/" + tab.ID + "/live"
	for _, body := range []string{`{"engine":"native"}`, `{"engine":"x"}`, `{"viewport":{}}`, `{"viewport":{"width":-1,"height":2}}`, `{"viewport":{"width":1.0,"height":2}}`, `{"engine":"remote","engine":"remote"}`, `{"url":"file:///etc/passwd"}`} {
		w := liveCall(f.h, "POST", path, body)
		liveAssert(t, w.Code == 400, w.Code, w.Body.String(), body)
	}
	w := liveCall(f.h, "POST", path, `{}`)
	liveAssert(t, w.Code == 200, w.Code, w.Body.String())
	s := f.provider.r.sessions[tab.ID]
	s.controller = browserlive.ControllerAgent
	w = liveCall(f.h, "POST", path+"/nav", `{"action":"reload"}`)
	liveAssert(t, w.Code == 409 && strings.Contains(w.Body.String(), "not_driver"), w.Code, w.Body.String())
	s.controller = browserlive.ControllerHuman
	w = liveCall(f.h, "POST", path+"/control", `{"action":"take_over"}`)
	liveAssert(t, w.Code == 200 && s.control == browserlive.ControlTakeOver, w.Code, w.Body.String())
	s.shot = browserlive.Screenshot{Bytes: []byte{1, 2, 3}, MIME: "image/jpeg", URL: "https://8.8.8.8/path"}
	w = liveCall(f.h, "POST", path+"/screenshot", "")
	liveAssert(t, w.Code == 200 && w.Header().Get("Cache-Control") == "no-store" && w.Header().Get("X-Otto-Page-Url") == s.shot.URL && w.Body.Len() == 3, w.Code, w.Header(), w.Body.String())
	w = liveCall(f.h, "PUT", "/api/v1/browser/live/settings", `{"max_sessions":8}`)
	liveAssert(t, w.Code == 200, w.Code, w.Body.String())
	raw, e := settings.New(f.store).Get(context.Background(), browserlive.SettingsKey)
	liveAssert(t, e == nil && strings.Contains(string(raw), `"max_sessions":8`), string(raw), e)
	w = liveCall(f.h, "POST", "/api/v1/browser/live/install", "")
	liveAssert(t, w.Code == 202, w.Code, w.Body.String())
	f.provider.r.job.State = browserlive.InstallInstalled
	w = liveCall(f.h, "POST", "/api/v1/browser/live/install", `{"build":"chrome"}`)
	liveAssert(t, w.Code == 200, w.Code, w.Body.String())
}
func TestLiveRoutesFeatureWorkspaceAndPrivacyAxes(t *testing.T) {
	f := newLiveFixture(t)
	tab := liveTab(t, f, "w")
	foreign := liveTab(t, f, "w2")
	f.actor.EffectiveUser = identity.User{ID: "member"}
	w := liveCall(f.h, "GET", "/api/v1/browser/live/status", "")
	liveAssert(t, w.Code == 403, w.Code, w.Body.String())
	grants := access.NewGrantsRepo(f.store)
	e := grants.SetGrants(context.Background(), "member", []access.Grant{{Feature: access.Browser, Capability: access.View}})
	liveAssert(t, e == nil, e)
	w = liveCall(f.h, "GET", "/api/v1/browser/live/status", "")
	liveAssert(t, w.Code == 200, w.Code, w.Body.String())
	path := "/api/v1/browser/tabs/" + tab.ID + "/live"
	w = liveCall(f.h, "HEAD", path, "")
	liveAssert(t, w.Code == 403 && w.Body.Len() == 0, w.Code, w.Body.String())
	w = liveCall(f.h, "GET", "/api/v1/browser/tabs/"+foreign.ID+"/live", "")
	liveAssert(t, w.Code == 403, w.Code, w.Body.String())
	e = grants.SetGrants(context.Background(), "member", []access.Grant{{Feature: access.Browser, Capability: access.Edit}})
	liveAssert(t, e == nil, e)
	w = liveCall(f.h, "POST", path, `{}`)
	liveAssert(t, w.Code == 403, w.Code, w.Body.String())
	_, e = f.store.Writer.Exec(`UPDATE workspace_members SET role='editor' WHERE user_id='member'`)
	liveAssert(t, e == nil, e)
	f.provider.r.sessions[tab.ID] = &liveFakeSession{live: true, info: browserlive.LiveSessionInfo{TabID: tab.ID, WorkspaceID: "w", OwnerID: "other"}}
	w = liveCall(f.h, "DELETE", path, "")
	liveAssert(t, w.Code == 404, w.Code, w.Body.String())
	_, e = f.store.Writer.Exec(`UPDATE workspace_members SET role='admin' WHERE user_id='member'`)
	liveAssert(t, e == nil, e)
	w = liveCall(f.h, "GET", path, "")
	liveAssert(t, w.Code == 200, w.Code, w.Body.String())
	w = liveCall(f.h, "PUT", "/api/v1/browser/live/settings", `{}`)
	liveAssert(t, w.Code == 403, w.Code, w.Body.String())
	e = grants.SetGrants(context.Background(), "member", []access.Grant{{Feature: access.Browser, Capability: access.Admin}})
	liveAssert(t, e == nil, e)
	w = liveCall(f.h, "PUT", "/api/v1/browser/live/settings", `{}`)
	liveAssert(t, w.Code == 200, w.Code, w.Body.String())
}
func TestLiveOwnerActualLazySettingsAndIdempotentShutdown(t *testing.T) {
	f := newLiveFixture(t)
	raw := []byte(`{"max_sessions":9}`)
	liveAssert(t, settings.New(f.store).Put(context.Background(), browserlive.SettingsKey, raw) == nil)
	owner, e := NewLiveRuntimeOwner(LiveOwnerOptions{Store: f.store, Events: f.bus, Runtime: browserlive.RuntimeOptions{DataDir: t.TempDir(), Platform: func() string { return "" }}})
	liveAssert(t, e == nil, e)
	liveAssert(t, owner.IfStarted() == nil)
	liveAssert(t, owner.CloseTab(context.Background(), "none", "closed") == nil)
	liveAssert(t, owner.IfStarted() == nil)
	rt, e := owner.Runtime(context.Background())
	liveAssert(t, e == nil && rt.Settings().MaxSessions == 9, e)
	again, e := owner.Runtime(context.Background())
	liveAssert(t, e == nil && rt == again, e)
	liveAssert(t, !rt.Status().PlatformSupported)
	liveAssert(t, owner.Shutdown(context.Background()) == nil)
	liveAssert(t, owner.Shutdown(context.Background()) == nil)
	_, e = owner.Runtime(context.Background())
	liveAssert(t, e != nil, "closed runtime owner reopened")
}
func TestLiveConstructorsRejectMissingStateHandles(t *testing.T) {
	f := newLiveFixture(t)
	_, e := NewLiveRuntimeOwner(LiveOwnerOptions{Store: &state.Store{}, Events: f.bus})
	liveAssert(t, e != nil, "accepted invalid state owner")
	_, e = NewServerLiveHooks(LiveHooksOptions{Store: &state.Store{}, Events: f.bus})
	liveAssert(t, e != nil, "accepted invalid audit/approval state")
}
func TestLiveOwnerCanceledInitializationDoesNotLatchDefaults(t *testing.T) {
	f := newLiveFixture(t)
	owner, e := NewLiveRuntimeOwner(LiveOwnerOptions{Store: f.store, Events: f.bus, Runtime: browserlive.RuntimeOptions{DataDir: t.TempDir(), Platform: func() string { return "" }}})
	liveAssert(t, e == nil, e)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e = owner.Runtime(ctx)
	liveAssert(t, e != nil && owner.IfStarted() == nil, "canceled lookup initialized defaults", e)
	liveAssert(t, owner.Shutdown(context.Background()) == nil)
}
func TestLiveScreenshotBodySizeHintPreserved(t *testing.T) {
	f := newLiveFixture(t)
	tab := liveTab(t, f, "w")
	f.provider.started = true
	f.provider.r.sessions[tab.ID] = &liveFakeSession{live: true, info: browserlive.LiveSessionInfo{TabID: tab.ID, WorkspaceID: "w", OwnerID: "root"}, shot: browserlive.Screenshot{Bytes: make([]byte, 4096), MIME: "image/png", URL: "https://8.8.8.8"}}
	w := liveCall(f.h, "POST", "/api/v1/browser/tabs/"+tab.ID+"/live/screenshot", `{}`)
	liveAssert(t, w.Code == 200 && w.Header().Get("Content-Length") == "4096", w.Code, w.Header())
}
func TestLiveSourceEveryRouteFeatureClassification(t *testing.T) {
	f := newLiveFixture(t)
	tab := liveTab(t, f, "w")
	f.actor.EffectiveUser = identity.User{ID: "member"}
	_, e := f.store.Writer.Exec(`UPDATE workspace_members SET role='admin' WHERE user_id='member'`)
	liveAssert(t, e == nil, e)
	base := "/api/v1/browser/tabs/" + tab.ID + "/live"
	for _, c := range []struct {
		method, path, body string
		cap                access.Capability
	}{{"GET", "/api/v1/browser/live/status", "", access.View}, {"PUT", "/api/v1/browser/live/settings", `{}`, access.Admin}, {"POST", "/api/v1/browser/live/install", `{}`, access.Admin}, {"GET", "/api/v1/workspaces/w/browser/live", "", access.View}, {"GET", base, "", access.View}, {"POST", base, `{}`, access.Edit}, {"DELETE", base, "", access.Edit}, {"POST", base + "/nav", `{"action":"reload"}`, access.Edit}, {"POST", base + "/control", `{"action":"take_over"}`, access.Edit}, {"POST", base + "/screenshot", `{}`, access.Edit}, {"HEAD", base, "", access.Edit}} {
		t.Run(c.method+c.path, func(t *testing.T) {
			grants := access.NewGrantsRepo(f.store)
			e := grants.SetGrants(context.Background(), "member", []access.Grant{{Feature: access.Browser, Capability: c.cap - 1}})
			liveAssert(t, e == nil, e)
			w := liveCall(f.h, c.method, c.path, c.body)
			liveAssert(t, w.Code == 403, w.Code, w.Body.String())
			if c.method != "HEAD" {
				liveAssert(t, strings.Contains(w.Body.String(), "requires browser:"+c.cap.String()), w.Body.String())
			}
			e = grants.SetGrants(context.Background(), "member", []access.Grant{{Feature: access.Browser, Capability: c.cap}})
			liveAssert(t, e == nil, e)
			f.provider.started = true
			f.provider.r.sessions[tab.ID] = &liveFakeSession{live: true, info: browserlive.LiveSessionInfo{TabID: tab.ID, WorkspaceID: "w", OwnerID: "member"}, shot: browserlive.Screenshot{MIME: "image/png", Bytes: []byte{1}}}
			w = liveCall(f.h, c.method, c.path, c.body)
			liveAssert(t, w.Code >= 200 && w.Code < 300, w.Code, w.Body.String())
		})
	}
}
