package browserhttp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"otto/internal/access"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/browser"
	"otto/internal/browserlive"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/rustdebug"
	"otto/internal/serdejson"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	framews "otto/internal/websocket"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type LiveOptions struct {
	Store         *state.Store
	Events        *events.Bus
	Resolve       func(*http.Request) (auth.Context, error)
	Policy        Policy
	Authenticator framews.Authenticator
	Runtime       LiveProvider
	Ticks         func(time.Duration) (<-chan time.Time, func())
}
type liveLease struct {
	ctx    context.Context
	cancel context.CancelFunc
	conn   net.Conn
}
type LiveHandler struct {
	o        LiveOptions
	tabs     *browser.TabsRepo
	roles    *access.RoleChecker
	grants   *access.GrantsRepo
	mu       sync.Mutex
	closing  bool
	leases   map[*liveLease]struct{}
	handlers sync.WaitGroup
}

var liveRoutes = []route{{"GET", "/api/v1/browser/live/status", "live.status"}, {"PUT", "/api/v1/browser/live/settings", "live.settings"}, {"POST", "/api/v1/browser/live/install", "live.install"}, {"GET", "/api/v1/workspaces/{wid}/browser/live", "live.list"}, {"GET", "/api/v1/browser/tabs/{id}/live", "live.get"}, {"POST", "/api/v1/browser/tabs/{id}/live", "live.open"}, {"DELETE", "/api/v1/browser/tabs/{id}/live", "live.close"}, {"POST", "/api/v1/browser/tabs/{id}/live/nav", "live.nav"}, {"POST", "/api/v1/browser/tabs/{id}/live/control", "live.control"}, {"POST", "/api/v1/browser/tabs/{id}/live/screenshot", "live.screenshot"}}

func NewLiveRoutes(o LiveOptions) (*LiveHandler, error) {
	if o.Store == nil || o.Events == nil || o.Resolve == nil || nilDependency(o.Policy) || nilDependency(o.Authenticator) || nilDependency(o.Runtime) {
		return nil, errors.New("browser live HTTP requires actual state, event bus, authentication, policy and live runtime owner")
	}
	tabs, e := browser.NewTabsRepo(o.Store)
	if e != nil {
		return nil, e
	}
	if o.Ticks == nil {
		o.Ticks = func(d time.Duration) (<-chan time.Time, func()) { t := time.NewTicker(d); return t.C, t.Stop }
	}
	return &LiveHandler{o: o, tabs: tabs, roles: access.NewRoleChecker(o.Store), grants: access.NewGrantsRepo(o.Store), leases: make(map[*liveLease]struct{})}, nil
}
func (h *LiveHandler) Handles(r *http.Request) bool {
	for _, rt := range liveRoutes {
		if _, ok := match(rt.path, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return h.HandlesWS(r)
}
func (h *LiveHandler) HandlesWS(r *http.Request) bool {
	_, ok := match("/ws/browser/{tab_id}/live", r.URL.EscapedPath())
	return ok
}
func (h *LiveHandler) admitLease(ctx context.Context) (*liveLease, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing {
		return nil, false
	}
	ctx, cancel := context.WithCancel(ctx)
	l := &liveLease{ctx: ctx, cancel: cancel}
	h.leases[l] = struct{}{}
	h.handlers.Add(1)
	return l, true
}
func (h *LiveHandler) releaseLease(l *liveLease) {
	l.cancel()
	h.mu.Lock()
	delete(h.leases, l)
	h.mu.Unlock()
	h.handlers.Done()
}
func (h *LiveHandler) Close(ctx context.Context) error {
	h.mu.Lock()
	h.closing = true
	for l := range h.leases {
		l.cancel()
		if l.conn != nil {
			_ = l.conn.Close()
		}
	}
	h.mu.Unlock()
	done := make(chan struct{})
	go func() { h.handlers.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func LiveHTTPProblem(e error) (int, core.Problem) {
	var live *browserlive.LiveError
	if !errors.As(e, &live) {
		return core.AsProblem(e)
	}
	status, code := 502, "engine_unavailable"
	switch live.Kind {
	case browserlive.LiveUnsupported:
		status, code = 400, "unsupported_platform"
	case browserlive.LiveNotInstalled:
		status, code = 409, "engine_not_installed"
	case browserlive.LiveInvalid:
		status, code = 400, "invalid"
	case browserlive.LiveNotFound:
		status, code = 404, "not_found"
	case browserlive.LiveConflict:
		status, code = 409, "conflict"
	case browserlive.LiveTooMany:
		status, code = 429, "too_many_sessions"
	case browserlive.LiveBlocked:
		status, code = 400, "blocked"
	case browserlive.LiveAgentPaused:
		status, code = 409, "agent_paused"
	case browserlive.LiveTimeout:
		status, code = 502, "timeout"
	}
	return status, core.Problem{Code: code, Message: live.Error()}
}
func liveProblem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := LiveHTTPProblem(e)
	write(w, r, status, p)
}
func liveNotFound(w http.ResponseWriter, r *http.Request) {
	liveProblem(w, r, &browserlive.LiveError{Kind: browserlive.LiveNotFound})
}
func (h *LiveHandler) admit(w http.ResponseWriter, r *http.Request, rt route) (auth.Context, bool) {
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return a, false
	}
	if a.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return a, false
	}
	if a.MCPOnly {
		problem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return a, false
	}
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && a.Scope == nil
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if !read && !human && (rt.action == "live.settings" || rt.action == "live.install") {
		problem(w, r, forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"))
		return a, false
	}
	if e = h.o.Policy.Authorize(r, a, rt.path); e != nil {
		problem(w, r, e)
		return a, false
	}
	if a.Scope != nil {
		message := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			message = "share requires email-OTP verification"
		}
		problem(w, r, forbidden(message))
		return a, false
	}
	cap := access.Edit
	switch rt.action {
	case "live.status", "live.list":
		cap = access.View
	case "live.settings", "live.install":
		cap = access.Admin
	case "live.get":
		if r.Method == "GET" {
			cap = access.View
		}
	}
	if e = h.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Browser, cap, "requires browser:"+cap.String()); e != nil {
		problem(w, r, e)
		return a, false
	}
	return a, true
}
func (h *LiveHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l, ok := h.admitLease(r.Context())
	if !ok {
		write(w, r, 503, core.Problem{Code: "internal", Message: "browser live transport closed"})
		return
	}
	defer h.releaseLease(l)
	r = r.WithContext(l.ctx)
	if r.Method == "HEAD" {
		w = headResponse{w}
	}
	if h.HandlesWS(r) {
		telemetryrequest.SelectedRoute(r, "/ws/browser/{tab_id}/live")
		h.serveWS(w, r, l)
		return
	}
	allow := []string{}
	var fallback route
	for _, rt := range liveRoutes {
		p, ok := match(rt.path, r.URL.EscapedPath())
		if !ok {
			continue
		}
		if len(allow) == 0 {
			fallback = rt
		}
		allow = append(allow, rt.method)
		if rt.method == "GET" {
			allow = append(allow, "HEAD")
		}
		if r.Method != rt.method && !(r.Method == "HEAD" && rt.method == "GET") {
			continue
		}
		telemetryrequest.SelectedRoute(r, rt.path)
		a, ok := h.admit(w, r, rt)
		if !ok {
			return
		}
		for k, v := range p {
			if !utf8.ValidString(v) {
				httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+k+"`")
				return
			}
		}
		h.dispatch(w, r, a, rt.action, p)
		return
	}
	if len(allow) > 0 {
		telemetryrequest.SelectedRoute(r, fallback.path)
		if _, ok := h.admit(w, r, fallback); !ok {
			return
		}
		sort.Strings(allow)
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
		return
	}
	w.WriteHeader(404)
}
func (h *LiveHandler) canSee(ctx context.Context, user identity.User, info browserlive.LiveSessionInfo) bool {
	return user.IsRoot || user.ID == info.OwnerID || h.roles.Check(ctx, user, info.WorkspaceID, auth.Admin) == nil
}
func (h *LiveHandler) loadTab(w http.ResponseWriter, r *http.Request, id string) (browser.Tab, bool) {
	tab, ok, e := h.tabs.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return tab, false
	}
	if !ok {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "browser tab " + id})
		return tab, false
	}
	return tab, true
}
func (h *LiveHandler) visible(w http.ResponseWriter, r *http.Request, a auth.Context, id string) LiveSession {
	rt := h.o.Runtime.IfStarted()
	if rt == nil {
		liveNotFound(w, r)
		return nil
	}
	s := rt.Session(id)
	if s == nil || !h.canSee(r.Context(), a.EffectiveUser, s.Info()) {
		liveNotFound(w, r)
		return nil
	}
	return s
}
func (h *LiveHandler) editable(w http.ResponseWriter, r *http.Request, a auth.Context, id string) LiveSession {
	tab, ok := h.loadTab(w, r, id)
	if !ok {
		return nil
	}
	if e := h.o.Policy.Workspace(r.Context(), a, tab.WorkspaceID, auth.Editor); e != nil {
		problem(w, r, e)
		return nil
	}
	s := h.visible(w, r, a, id)
	if s != nil && !s.IsLive() {
		liveNotFound(w, r)
		return nil
	}
	return s
}
func (h *LiveHandler) runtime(w http.ResponseWriter, r *http.Request) LiveRuntime {
	rt, e := h.o.Runtime.Runtime(r.Context())
	if e != nil {
		problem(w, r, e)
		return nil
	}
	return rt
}
func (h *LiveHandler) audit(ctx context.Context, user, action string, target *string, detail any) {
	b, e := json.Marshal(detail)
	if e != nil {
		return
	}
	raw := json.RawMessage(b)
	_, _ = audit.New(h.o.Store).Insert(ctx, audit.NewAuditEntry{UserID: &user, Action: action, Target: target, Detail: &raw})
}

var liveViewportSchema = serdejson.Schema{Name: "Viewport", Fields: []serdejson.Field{{Name: "width", Kind: serdejson.Uint32, Required: true}, {Name: "height", Kind: serdejson.Uint32, Required: true}, {Name: "device_scale_factor", Kind: serdejson.Float64, Default: true}}}
var liveCreateSchema = serdejson.Schema{Name: "CreateLiveReq", Fields: []serdejson.Field{{Name: "engine", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "viewport", Kind: serdejson.Struct, Schema: &liveViewportSchema, Nullable: true, Default: true}, {Name: "profile", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "url", Kind: serdejson.String, Nullable: true, Default: true}}}
var liveInstallSchema = serdejson.Schema{Name: "InstallReq", Fields: []serdejson.Field{{Name: "build", Kind: serdejson.Enum, Variants: []string{"chrome", "chrome-headless-shell"}, Nullable: true, Default: true}}}
var liveSettingsSchema = serdejson.Schema{Name: "LiveSettingsPatch", Fields: []serdejson.Field{{Name: "build", Kind: serdejson.Enum, Variants: []string{"chrome", "chrome-headless-shell"}, Nullable: true}, {Name: "headed", Kind: serdejson.Bool, Nullable: true}, {Name: "max_sessions", Kind: serdejson.Uint32, Nullable: true}, {Name: "idle_timeout_secs", Kind: serdejson.Uint64, Nullable: true}, {Name: "downloads", Kind: serdejson.Enum, Variants: []string{"block", "quarantine"}, Nullable: true}}}

func liveBytes(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	b, e := io.ReadAll(io.LimitReader(r.Body, httpjson.DefaultBodyLimit+1))
	if e != nil {
		httpjson.Text(w, 400, "Failed to buffer the request body: "+e.Error())
		return nil, false
	}
	if len(b) > httpjson.DefaultBodyLimit {
		httpjson.Text(w, 413, "length limit exceeded")
		return nil, false
	}
	blank := true
	for _, c := range b {
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' && c != '\f' {
			blank = false
			break
		}
	}
	if blank {
		return []byte("{}"), true
	}
	return b, true
}
func liveBody(w http.ResponseWriter, r *http.Request, s serdejson.Schema) (map[string]json.RawMessage, bool) {
	b, ok := liveBytes(w, r)
	if !ok {
		return nil, false
	}
	v, e := serdejson.Parse(b, s)
	if e != nil {
		liveProblem(w, r, &browserlive.LiveError{Kind: browserlive.LiveInvalid, Message: "bad body: " + e.Plain()})
		return nil, false
	}
	return v, true
}
func liveJSON(w http.ResponseWriter, r *http.Request, s serdejson.Schema) (map[string]json.RawMessage, bool) {
	return httpjson.Decode(w, r, s)
}
func livePresent(b json.RawMessage) bool { return len(b) > 0 && string(b) != "null" }
func (h *LiveHandler) dispatch(w http.ResponseWriter, r *http.Request, a auth.Context, action string, p map[string]string) {
	ctx := r.Context()
	id := p["id"]
	switch action {
	case "live.status":
		if rt := h.runtime(w, r); rt != nil {
			write(w, r, 200, rt.Status())
		}
	case "live.settings":
		m, ok := liveJSON(w, r, liveSettingsSchema)
		if !ok {
			return
		}
		raw, _ := json.Marshal(m)
		var patch browserlive.LiveSettingsPatch
		if e := json.Unmarshal(raw, &patch); e != nil {
			problem(w, r, e)
			return
		}
		rt := h.runtime(w, r)
		if rt == nil {
			return
		}
		next, e := rt.Settings().Patched(patch)
		if e != nil {
			liveProblem(w, r, &browserlive.LiveError{Kind: browserlive.LiveInvalid, Message: e.Error()})
			return
		}
		b, _ := json.Marshal(next)
		if e = settings.New(h.o.Store).Put(ctx, browserlive.SettingsKey, b); e != nil {
			problem(w, r, e)
			return
		}
		rt.SetSettings(next)
		h.audit(ctx, a.EffectiveUser.ID, "browser.live.settings", nil, next)
		write(w, r, 200, next)
	case "live.install":
		m, ok := liveBody(w, r, liveInstallSchema)
		if !ok {
			return
		}
		rt := h.runtime(w, r)
		if rt == nil {
			return
		}
		build := rt.Settings().Build
		if livePresent(m["build"]) {
			_ = json.Unmarshal(m["build"], &build)
		}
		job, e := rt.StartInstall(build)
		if e != nil {
			liveProblem(w, r, e)
			return
		}
		code := 202
		if job.State == browserlive.InstallInstalled {
			code = 200
		} else {
			target := string(build)
			h.audit(ctx, a.EffectiveUser.ID, "browser.engine.install", &target, map[string]any{"version": job.Version})
		}
		write(w, r, code, job)
	case "live.list":
		wid := p["wid"]
		if e := h.o.Policy.Workspace(ctx, a, wid, auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
		out := []browserlive.LiveSessionInfo{}
		if rt := h.o.Runtime.IfStarted(); rt != nil {
			for _, s := range rt.SessionsIn(wid) {
				i := s.Info()
				if h.canSee(ctx, a.EffectiveUser, i) {
					out = append(out, i)
				}
			}
		}
		write(w, r, 200, out)
	case "live.get":
		tab, ok := h.loadTab(w, r, id)
		if !ok {
			return
		}
		if e := h.o.Policy.Workspace(ctx, a, tab.WorkspaceID, auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
		if s := h.visible(w, r, a, id); s != nil {
			write(w, r, 200, s.Info())
		}
	case "live.open":
		h.open(w, r, a, id)
	case "live.close":
		tab, ok := h.loadTab(w, r, id)
		if !ok {
			return
		}
		if e := h.o.Policy.Workspace(ctx, a, tab.WorkspaceID, auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		if rt := h.o.Runtime.IfStarted(); rt != nil {
			if s := rt.Session(id); s != nil {
				if !h.canSee(ctx, a.EffectiveUser, s.Info()) {
					liveNotFound(w, r)
					return
				}
				rt.Close(ctx, id, "closed")
			}
		}
		w.WriteHeader(204)
	case "live.nav":
		m, ok := liveJSON(w, r, serdejson.Schema{Name: "NavReq", Fields: []serdejson.Field{{Name: "action", Kind: serdejson.Enum, Required: true, Variants: []string{"goto", "back", "forward", "reload", "stop"}}, {Name: "url", Kind: serdejson.String, Default: true, Nullable: true}}})
		if !ok {
			return
		}
		s := h.editable(w, r, a, id)
		if s == nil {
			return
		}
		if s.Controller() == browserlive.ControllerAgent {
			write(w, r, 409, core.Problem{Code: "not_driver", Message: "the agent is driving this tab — take over first"})
			return
		}
		act, _ := serdejson.ParseEnum(m["action"], []string{"goto", "back", "forward", "reload", "stop"})
		if e := s.Navigate(ctx, browserlive.NavAction(act), httpjson.StringField(m, "url")); e != nil {
			liveProblem(w, r, e)
			return
		}
		write(w, r, 200, s.Info())
	case "live.control":
		m, ok := liveJSON(w, r, serdejson.Schema{Name: "ControlReq", Fields: []serdejson.Field{{Name: "action", Kind: serdejson.Enum, Required: true, Variants: []string{"take_over", "hand_back"}}}})
		if !ok {
			return
		}
		s := h.editable(w, r, a, id)
		if s == nil {
			return
		}
		act, _ := serdejson.ParseEnum(m["action"], []string{"take_over", "hand_back"})
		s.Control(a.EffectiveUser.ID, browserlive.ControlAction(act))
		write(w, r, 200, s.Info())
	case "live.screenshot":
		b, ok := liveBytes(w, r)
		if !ok {
			return
		}
		var req browserlive.ScreenshotRequest
		if e := json.Unmarshal(b, &req); e != nil {
			var se *serdejson.Error
			message := e.Error()
			if errors.As(e, &se) {
				message = se.Plain()
			}
			liveProblem(w, r, &browserlive.LiveError{Kind: browserlive.LiveInvalid, Message: "bad body: " + message})
			return
		}
		s := h.editable(w, r, a, id)
		if s == nil {
			return
		}
		shot, e := s.Screenshot(ctx, req)
		if e != nil {
			liveProblem(w, r, e)
			return
		}
		w.Header().Set("Content-Type", shot.MIME)
		w.Header().Set("Content-Length", strconv.Itoa(len(shot.Bytes)))
		if validLiveHeader(shot.URL) {
			w.Header().Set("X-Otto-Page-Url", shot.URL)
		}
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(200)
		_, _ = w.Write(shot.Bytes)
	}
}
func validLiveHeader(v string) bool {
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 && v[i] != '\t' || v[i] == 0x7f {
			return false
		}
	}
	return true
}
func (h *LiveHandler) open(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	m, ok := liveBody(w, r, liveCreateSchema)
	if !ok {
		return
	}
	engine := httpjson.StringField(m, "engine")
	if engine != nil && *engine != "remote" {
		message := "a native (desktop webview) tab needs no daemon session"
		if *engine != "native" {
			message = "unknown engine " + rustdebug.Quote(*engine) + ` (expected "remote")`
		}
		liveProblem(w, r, &browserlive.LiveError{Kind: browserlive.LiveInvalid, Message: message})
		return
	}
	tab, ok := h.loadTab(w, r, id)
	if !ok {
		return
	}
	ctx := r.Context()
	if e := h.o.Policy.Workspace(ctx, a, tab.WorkspaceID, auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	var explicit *string
	if u := httpjson.StringField(m, "url"); u != nil && strings.TrimSpace(*u) != "" {
		v, e := browserlive.ValidateNavURL(ctx, strings.TrimSpace(*u), nil)
		if e != nil {
			liveProblem(w, r, e)
			return
		}
		explicit = &v
	}
	rt := h.runtime(w, r)
	if rt == nil {
		return
	}
	old := rt.Session(tab.ID)
	reattach := old != nil && old.IsLive() && old.Info().OwnerID == a.EffectiveUser.ID
	target := explicit
	if target == nil && !reattach {
		u := strings.TrimSpace(tab.URL)
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			if v, e := browserlive.ValidateNavURL(ctx, u, nil); e == nil {
				target = &v
			}
		}
	}
	profile := browserlive.EphemeralProfile
	if p := httpjson.StringField(m, "profile"); p != nil {
		profile = *p
	}
	viewport := browserlive.DefaultViewport()
	if livePresent(m["viewport"]) {
		v, _ := serdejson.Parse(m["viewport"], liveViewportSchema)
		_ = json.Unmarshal(v["width"], &viewport.Width)
		_ = json.Unmarshal(v["height"], &viewport.Height)
		if livePresent(v["device_scale_factor"]) {
			_ = json.Unmarshal(v["device_scale_factor"], &viewport.DeviceScaleFactor)
		}
	}
	session, _, e := rt.Open(ctx, browserlive.OpenParams{TabID: tab.ID, WorkspaceID: tab.WorkspaceID, OwnerID: a.EffectiveUser.ID, Profile: profile, Viewport: viewport, URL: target})
	if e != nil {
		liveProblem(w, r, e)
		return
	}
	if tab.Mode != "live" {
		if e = h.tabs.SetMode(ctx, tab.ID, "live"); e == nil {
			if updated, ok, e := h.tabs.Get(ctx, tab.ID); e == nil && ok {
				raw, _ := json.Marshal(updated)
				_, _ = h.o.Events.Publish(events.BrowserTabUpdated{WorkspaceID: updated.WorkspaceID, Tab: raw})
			}
		}
	}
	write(w, r, 200, session.Info())
}
