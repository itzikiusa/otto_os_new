// Package sessionhttp adapts ordinary Session Rooms routes to the actual room,
// session-manager, archive, auth and state services. It never mounts a daemon.
package sessionhttp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/hostguard"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/rooms/session"
	"otto/internal/rooms/session/engines"
	"otto/internal/serdejson"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Options struct {
	Store     *state.Store
	Auth      *auth.Repo
	Service   *session.Service
	HostGuard *hostguard.Guard
	// The actual composition root supplies its central source policy, including
	// managed read-only and request-credential/root-withholding semantics.
	RequestGuard func(*http.Request, auth.Context, string) error
}
type Server struct {
	o           Options
	handler     http.Handler
	grants      *access.GrantsRepo
	roles       *access.RoleChecker
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	closed      bool
	wg          sync.WaitGroup
	done        chan struct{}
	connections map[net.Conn]struct{}
}

func New(o Options) (*Server, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Auth == nil || o.Service == nil || o.HostGuard == nil || o.RequestGuard == nil {
		return nil, errors.New("session room HTTP requires actual state, auth, service, host and central request guards")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{o: o, grants: access.NewGrantsRepo(o.Store), roles: access.NewRoleChecker(o.Store), ctx: ctx, cancel: cancel, done: make(chan struct{}), connections: map[net.Conn]struct{}{}}
	s.handler = o.HostGuard.Middleware(http.HandlerFunc(s.serve))
	return s, nil
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		problem(w, r, core.Error{Kind: core.Conflict, Detail: "Session rooms closed"})
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()
	ctx, cancel := context.WithCancel(r.Context())
	interrupted := make(chan struct{})
	body := r.Body
	stop := context.AfterFunc(s.ctx, func() {
		defer close(interrupted)
		cancel()
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(time.Now())
		_ = controller.SetWriteDeadline(time.Now())
		// Context cancellation cannot unblock an arbitrary admitted body reader.
		// Close the captured request body as part of shutdown ownership, after
		// deadlines interrupt network-backed reads and their close/drain path.
		if body != nil {
			_ = body.Close()
		}
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
		cancel()
	}()
	s.handler.ServeHTTP(w, r.WithContext(ctx))
}

// Close joins HTTP/socket ownership only. The caller owns the borrowed room
// service and closes it afterward, before its manager/state dependencies.
func (s *Server) Close(ctx context.Context) error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.cancel()
		for c := range s.connections {
			_ = c.Close()
		}
		go func() { s.wg.Wait(); close(s.done) }()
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
func write(w http.ResponseWriter, r *http.Request, status int, value any) {
	b, e := orderedjson.Marshal(value)
	if e != nil {
		status = 500
		b = []byte(`{"code":"internal","message":"internal: response serialization failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(b)
	}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}

type route struct {
	name, template, methods string
	public                  bool
}

var routes = []route{
	{"join", "/api/v1/room-join", "POST", true},
	{"create", "/api/v1/sessions/{id}/room", "POST", false},
	{"list", "/api/v1/rooms", "GET,HEAD", false},
	{"end", "/api/v1/rooms/{id}", "DELETE", false},
	{"invite", "/api/v1/rooms/{id}/invites", "POST", false},
	{"ice", "/api/v1/room-settings", "GET,HEAD,PUT", false},
	{"recap-create", "/api/v1/rooms/{id}/recaps", "POST", false},
	{"recaps", "/api/v1/room-recaps", "GET,HEAD", false},
	{"recap-detail", "/api/v1/room-recaps/{id}", "GET,HEAD", false},
	{"recap-revision", "/api/v1/room-recaps/{id}/revision", "GET,HEAD", false},
	{"recap-export", "/api/v1/room-recaps/{id}/export", "GET,HEAD", false},
	{"recap-image", "/api/v1/room-recaps/{id}/images/{image}", "GET,HEAD", false},
	{"recap-audio", "/api/v1/room-recaps/{id}/audio", "POST", false},
	{"recap-screen", "/api/v1/room-recaps/{id}/screen", "POST", false},
	{"recap-gap", "/api/v1/room-recaps/{id}/gap", "POST", false},
	{"recap-summary", "/api/v1/room-recaps/{id}/summary", "POST,DELETE", false},
	{"recap-settings", "/api/v1/room-recap-settings", "GET,HEAD,PUT", false},
	{"recap-capabilities", "/api/v1/room-recap-capabilities", "GET,HEAD", false},
}

func match(path, template string) (map[string]string, bool) {
	parts, want := strings.Split(path, "/"), strings.Split(template, "/")
	if len(parts) != len(want) {
		return nil, false
	}
	out := map[string]string{}
	for i, p := range want {
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
			if parts[i] == "" {
				return nil, false
			}
			out[p[1:len(p)-1]] = parts[i]
		} else if p != parts[i] {
			return nil, false
		}
	}
	return out, true
}
func (s *Server) authenticate(r *http.Request, rt route) (auth.Context, error) {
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
	if e = s.o.RequestGuard(r, a, rt.template); e != nil {
		return a, e
	}
	if a.Scope != nil {
		reason := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			reason = "share requires email-OTP verification"
		}
		return a, core.Error{Kind: core.Forbidden, Detail: reason}
	}
	feature, need := access.Agents, access.Edit
	if rt.name == "ice" || rt.name == "recap-settings" {
		feature, need = access.Settings, access.Admin
	} else if r.Method == "GET" && (rt.name == "list" || strings.HasPrefix(rt.name, "recap")) {
		need = access.View
	}
	e = s.grants.CheckGlobal(r.Context(), a.EffectiveUser, feature, need, "requires "+feature.String()+":"+need.String())
	return a, e
}
func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if s.terminalRoute(w, r) {
		return
	}
	if s.membershipRoute(w, r) {
		return
	}
	for _, rt := range routes {
		params, ok := match(r.URL.EscapedPath(), rt.template)
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, rt.template)
		allowed := false
		for _, method := range strings.Split(rt.methods, ",") {
			allowed = allowed || r.Method == method
		}
		if !allowed {
			w.Header().Set("Allow", rt.methods)
			w.WriteHeader(405)
			return
		}
		var a auth.Context
		var e error
		if !rt.public {
			a, e = s.authenticate(r, rt)
			if e != nil {
				problem(w, r, e)
				return
			}
		}
		for k, p := range params {
			decoded, failure := url.PathUnescape(p)
			if failure != nil || !utf8.ValidString(decoded) {
				httpjson.Text(w, 400, "Invalid URL: Cannot percent-decode invalid UTF-8")
				return
			}
			params[k] = decoded
		}
		s.route(w, r, rt, a, params)
		return
	}
	w.WriteHeader(404)
}
func assign(fields map[string]json.RawMessage, schema httpjson.Schema, dst any) {
	o := orderedjson.New()
	for _, f := range schema.Fields {
		raw, ok := fields[f.Name]
		if !ok {
			continue
		}
		if f.Kind == httpjson.Enum {
			v, e := serdejson.ParseEnum(raw, f.Variants)
			if e != nil {
				panic(e)
			}
			o.Set(f.Name, v)
		} else {
			o.Set(f.Name, raw)
		}
	}
	raw, e := orderedjson.Marshal(o)
	if e != nil {
		panic(e)
	}
	if e = json.Unmarshal(raw, dst); e != nil {
		panic(e)
	}
}
func (s *Server) route(w http.ResponseWriter, r *http.Request, rt route, a auth.Context, p map[string]string) {
	schema, hasBody := bodySchema(rt.name, r.Method)
	fields := map[string]json.RawMessage{}
	if hasBody {
		var ok bool
		fields, ok = httpjson.Decode(w, r, schema)
		if !ok {
			return
		}
	}
	// Query extraction precedes owner_auth in the source detail handler.
	var after uint64
	limit := uint64(200)
	if rt.name == "recap-detail" {
		var e error
		after, limit, e = page(r.URL.RawQuery)
		if e != nil {
			httpjson.Text(w, 400, e.Error())
			return
		}
	}
	if !rt.public {
		if e := session.OwnerAuth(a); e != nil {
			problem(w, r, e)
			return
		}
	}
	ctx, owner := r.Context(), a.EffectiveUser.ID
	id := p["id"]
	var result any
	var e error
	switch rt.name {
	case "join":
		var req struct {
			RoomID string `json:"room_id"`
			Invite string `json:"invite"`
			Name   string `json:"name"`
		}
		assign(fields, schema, &req)
		result, e = s.o.Service.Registry().Join(req.RoomID, req.Invite, req.Name)
	case "create":
		var req struct {
			Name string `json:"name"`
		}
		assign(fields, schema, &req)
		row, failure := s.o.Service.Manager().Get(ctx, id)
		if failure != nil {
			e = failure
			break
		}
		if row.CreatedBy != owner {
			e = core.Error{Kind: core.Forbidden, Detail: "Only the session owner can start a room"}
			break
		}
		if e = s.roles.Check(ctx, a.EffectiveUser, row.WorkspaceID, auth.Editor); e != nil {
			break
		}
		result, e = s.o.Service.Open(ctx, row, a.RealUser.ID, req.Name)
	case "list":
		result, e = s.o.Service.List(ctx, owner)
	case "end":
		e = s.o.Service.End(ctx, id, owner)
	case "invite":
		var req struct {
			Role session.Role `json:"role"`
		}
		assign(fields, schema, &req)
		result, e = s.o.Service.Invite(ctx, id, owner, a.RealUser.ID, req.Role)
	case "ice":
		if !auth.RootAuthority(ctx, a.EffectiveUser) {
			e = auth.RootRefusal(ctx)
			break
		}
		if r.Method == "PUT" {
			var req session.RoomSettingsRequest
			assign(fields, schema, &req)
			result, e = s.o.Service.ICE().PutSettings(ctx, req)
		} else {
			result, e = s.o.Service.ICE().Settings(ctx)
		}
	case "recap-settings":
		if !auth.RootAuthority(ctx, a.EffectiveUser) {
			e = auth.RootRefusal(ctx)
			break
		}
		if r.Method == "PUT" {
			var req engines.Config
			assign(fields, schema, &req)
			result, e = s.o.Service.PutRecapSettings(ctx, req)
		} else {
			result, e = s.o.Service.RecapSettings(ctx)
		}
	case "recap-capabilities":
		result, e = s.o.Service.RecapCapabilities(ctx)
	case "recap-create":
		var req struct {
			Allow bool `json:"allow_unavailable_speech"`
		}
		assign(fields, schema, &req)
		result, e = s.o.Service.CreateRecap(ctx, owner, id, req.Allow)
	case "recaps":
		result, e = s.o.Service.Recaps(ctx, owner)
	case "recap-detail":
		n := int(min(limit, uint64(^uint(0)>>1)))
		result, e = s.o.Service.RecapDetail(ctx, owner, id, after, n)
	case "recap-revision":
		result, e = s.o.Service.RecapRevision(ctx, owner, id)
	case "recap-image":
		var b []byte
		b, e = s.o.Service.RecapImage(ctx, owner, id, p["image"])
		if e == nil {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			w.WriteHeader(200)
			if r.Method != "HEAD" {
				_, _ = w.Write(b)
			}
			return
		}
	case "recap-export":
		var export session.RecapExport
		export, e = s.o.Service.RecapExport(ctx, owner, id)
		if e == nil {
			defer export.File.Close()
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.Header().Set("Content-Disposition", "attachment; filename=room-recap.jsonl")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(200)
			telemetryrequest.ResponseReady(r.Context(), 200)
			if r.Method != "HEAD" {
				_ = http.NewResponseController(w).Flush()
				if _, e = io.CopyN(w, export.File, int64(export.Extent)); e != nil {
					panic(http.ErrAbortHandler)
				}
				if _, e = w.Write(export.Tail); e != nil {
					panic(http.ErrAbortHandler)
				}
			}
			return
		}
	case "recap-audio":
		var req session.RecapAudioRequest
		assign(fields, schema, &req)
		e = s.o.Service.RecapAudio(ctx, owner, id, req)
		result = map[string]bool{"queued": true}
	case "recap-screen":
		var req session.RecapScreenRequest
		assign(fields, schema, &req)
		e = s.o.Service.RecapScreen(ctx, owner, id, req)
		result = map[string]bool{"queued": true}
	case "recap-gap":
		var req session.RecapGapRequest
		assign(fields, schema, &req)
		e = s.o.Service.RecapGap(ctx, owner, id, req)
		result = map[string]bool{"queued": true}
	case "recap-summary":
		if r.Method == "DELETE" {
			e = s.o.Service.CancelRecapSummary(ctx, owner, id)
		} else {
			e = s.o.Service.QueueRecapSummary(ctx, owner, id)
			result = map[string]bool{"queued": true}
		}
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	if result == nil {
		w.WriteHeader(204)
		return
	}
	write(w, r, 200, result)
}
