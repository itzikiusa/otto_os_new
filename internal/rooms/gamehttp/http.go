// Package gamehttp implements the source game-room routes over the real
// capability registry. It owns admitted requests, sockets and maintainers;
// construction never starts a listener or mounts a daemon route.
package gamehttp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/hostguard"
	"otto/internal/httpjson"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/rooms/games"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const bodyLimit = 2048

type Options struct {
	Store     *state.Store
	Auth      *auth.Repo
	Registry  *games.Registry
	HostGuard *hostguard.Guard
	BaseURL   string
	// RequestGuard is the actual host's source global request policy (including
	// managed read-only admission); it runs before grants and JSON extraction.
	RequestGuard func(*http.Request, auth.Context) error
}
type timings struct{ maintain, heartbeat, inbound, send time.Duration }
type Server struct {
	o           Options
	settings    *settings.SettingsRepo
	grants      *access.GrantsRepo
	handler     http.Handler
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	closed      bool
	wg          sync.WaitGroup
	done        chan struct{}
	connections map[net.Conn]struct{}
	rooms       map[string]*games.Room
	timings     timings
}

func New(o Options) (*Server, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Auth == nil || o.Registry == nil || o.HostGuard == nil || o.RequestGuard == nil {
		return nil, errors.New("game rooms require actual state, auth, registry, host guard and request guard")
	}
	if _, e := validOrigin(o.BaseURL); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{o: o, settings: settings.New(o.Store), grants: access.NewGrantsRepo(o.Store), ctx: ctx, cancel: cancel, done: make(chan struct{}), connections: make(map[net.Conn]struct{}), rooms: make(map[string]*games.Room), timings: timings{time.Second, time.Second, 15 * time.Second, 2 * time.Second}}
	s.handler = o.HostGuard.Middleware(http.HandlerFunc(s.serve))
	return s, nil
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		problem(w, r, core.Error{Kind: core.Conflict, Detail: "Game rooms closed"})
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()
	ctx, cancel := context.WithCancel(r.Context())
	interrupted := make(chan struct{})
	stop := context.AfterFunc(s.ctx, func() {
		defer close(interrupted)
		cancel()
		// Request context cancellation alone does not interrupt net/http's Body
		// read. During owned shutdown wake a slow admitted reader on its actual
		// connection; do not install an ordinary request timeout.
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
		cancel()
	}()
	s.handler.ServeHTTP(w, r.WithContext(ctx))
}
func (s *Server) Close(ctx context.Context) error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.cancel()
		for c := range s.connections {
			_ = c.Close()
		}
		go func() {
			s.wg.Wait()
			s.mu.Lock()
			for id, room := range s.rooms {
				room.Close("Game room closed")
				s.o.Registry.Forget(id)
				delete(s.rooms, id)
			}
			s.mu.Unlock()
			close(s.done)
		}()
	}
	done := s.done
	s.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func write(w http.ResponseWriter, r *http.Request, status int, v any) {
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		status = 500
		raw = []byte(`{"code":"internal","message":"internal: response serialization failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}
func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.EscapedPath()
	switch path {
	case "/api/v1/game-rooms", "/api/v1/game-room-join":
		telemetryrequest.SelectedRoute(r, path)
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(405)
			return
		}
		if path == "/api/v1/game-rooms" {
			s.create(w, r)
		} else {
			s.join(w, r)
		}
		return
	}
	if id, ok := strings.CutPrefix(path, "/ws/game-rooms/"); ok && id != "" && !strings.Contains(id, "/") {
		telemetryrequest.SelectedRoute(r, "/ws/game-rooms/{id}")
		if r.Method != "GET" && r.Method != "HEAD" {
			w.Header().Set("Allow", "GET,HEAD")
			w.WriteHeader(405)
			return
		}
		decoded, e := url.PathUnescape(id)
		if e != nil || !utf8.ValidString(decoded) {
			httpjson.Text(w, 400, "Invalid URL: Cannot percent-decode invalid UTF-8")
			return
		}
		s.upgrade(w, r, decoded)
		return
	}
	w.WriteHeader(404)
}
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	kind, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if e != nil || !(kind == "application/json" || strings.HasPrefix(kind, "application/") && strings.HasSuffix(kind, "+json")) {
		httpjson.Text(w, 415, "Expected request with `Content-Type: application/json`")
		return nil, false
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, bodyLimit+1))
	if e != nil {
		httpjson.Text(w, 400, "Failed to buffer the request body: "+e.Error())
		return nil, false
	}
	if len(raw) > bodyLimit {
		httpjson.Text(w, 413, "Failed to buffer the request body: length limit exceeded")
		return nil, false
	}
	return raw, true
}
func (s *Server) authenticate(r *http.Request) (auth.Context, error) {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
		return auth.Context{}, core.Error{Kind: core.Unauthorized}
	}
	a, e := s.o.Auth.Authenticate(r.Context(), header[7:])
	if e != nil {
		return a, e
	}
	if a.MCPOnly {
		return a, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"}
	}
	if e := s.o.RequestGuard(r, a); e != nil {
		return a, e
	}
	if a.Scope != nil {
		reason := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			reason = "share requires email-OTP verification"
		}
		return a, core.Error{Kind: core.Forbidden, Detail: reason}
	}
	e = s.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, access.View, "requires agents:view")
	return a, e
}
func ownerAuth(a auth.Context) error {
	if a.Scope != nil || a.MCPOnly || a.MCPScope != nil || a.MCPInternal || a.ManagedSessionID != nil || a.RealUser.ID != a.EffectiveUser.ID {
		return core.Error{Kind: core.Forbidden, Detail: "Rooms require a normal session-owner credential"}
	}
	return nil
}
func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	a, e := s.authenticate(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	raw, ok := readBody(w, r)
	if !ok {
		return
	}
	fields, rejection := httpjson.Parse(raw, createSchema)
	if rejection != nil {
		httpjson.Text(w, rejection.Status, rejection.Message)
		return
	}
	if e = ownerAuth(a); e != nil {
		problem(w, r, e)
		return
	}
	origin, e := s.publicOrigin(r.Context())
	if e != nil {
		problem(w, r, e)
		return
	}
	cfg, e := parseConfig(fields["config"])
	if e != nil {
		problem(w, r, e)
		return
	}
	var name string
	_ = json.Unmarshal(fields["name"], &name)
	credential, e := s.o.Registry.Create(a.EffectiveUser.ID, name, cfg)
	if e != nil {
		problem(w, r, e)
		return
	}
	room, e := s.o.Registry.Get(credential.RoomID)
	if e != nil {
		problem(w, r, e)
		return
	}
	if !s.maintain(credential.RoomID, room) {
		room.Close("Game room closed")
		s.o.Registry.Forget(credential.RoomID)
		problem(w, r, core.Error{Kind: core.Conflict, Detail: "Game rooms closed"})
		return
	}
	inviteURL := origin + "/#/game-room/" + credential.RoomID + "?invite=" + *credential.Invite
	credential.InviteURL = &inviteURL
	w.Header().Set("Cache-Control", "no-store")
	write(w, r, 200, credential)
}
func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	raw, ok := readBody(w, r)
	if !ok {
		return
	}
	fields, rejection := httpjson.Parse(raw, joinSchema)
	if rejection != nil {
		httpjson.Text(w, rejection.Status, rejection.Message)
		return
	}
	str := func(k string) string { var v string; _ = json.Unmarshal(fields[k], &v); return v }
	c, e := s.o.Registry.Join(str("room_id"), str("invite"), str("name"))
	if e != nil {
		problem(w, r, e)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	write(w, r, 200, c)
}
func validOrigin(origin string) (string, error) {
	u, e := netguard.ParseURL(origin)
	if e != nil {
		return "", core.Error{Kind: core.Invalid, Detail: "Enter a valid room origin"}
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	hasPassword := false
	username := ""
	if u.User != nil {
		username = u.User.Username()
		_, hasPassword = u.User.Password()
	}
	if u.Hostname() == "tauri.localhost" || (u.Scheme != "https" && !(u.Scheme == "http" && local)) || username != "" || hasPassword || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(origin, "#") || u.Path != "/" {
		return "", core.Error{Kind: core.Invalid, Detail: "Room origin must be HTTPS (or loopback HTTP), without paths or credentials"}
	}
	return u.Scheme + "://" + u.Host, nil
}
func (s *Server) publicOrigin(ctx context.Context) (string, error) {
	raw, e := s.settings.Get(ctx, "room_public_origin")
	if e != nil {
		return "", e
	}
	origin := s.o.BaseURL
	var v *string
	if len(raw) > 0 && json.Unmarshal(raw, &v) == nil && v != nil {
		origin = *v
	}
	return validOrigin(origin)
}
func (s *Server) maintain(id string, room *games.Room) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.rooms[id] = room
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		tick := time.NewTicker(s.timings.maintain)
		defer tick.Stop()
		for {
			room.Maintain(time.Now())
			if room.View().Phase == games.Closed {
				s.o.Registry.Forget(id)
				s.mu.Lock()
				delete(s.rooms, id)
				s.mu.Unlock()
				return
			}
			select {
			case <-s.ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return true
}
