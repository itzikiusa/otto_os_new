// Package lsphttp mounts the source LSP catalog/install and pooled stdio socket.
package lsphttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/lsp"
	"otto/internal/pty"
	"otto/internal/secretpaths"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"otto/internal/workspaces"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Sessions interface {
	Create(context.Context, workspaces.Workspace, string, sessionmanager.CreateRequest, *pty.CommandSpec) (sessionmodel.Session, error)
	Input(context.Context, string, []byte) error
}
type Options struct {
	Store        *state.Store
	Registry     *lsp.Registry
	Pool         *lsp.Pool
	Sessions     Sessions
	DataDir      string
	Protected    *secretpaths.ProtectedSet
	ScratchRoot  func(identity.User, string) (bool, bool)
	Resolve      func(*http.Request) (auth.Context, error)
	Authenticate func(context.Context, string) (auth.Context, error)
	Authorize    func(*http.Request, auth.Context) error
	InstallDelay *time.Duration
}
type lease struct {
	ioOnce             sync.Once
	writer             http.ResponseWriter
	stopLife, stopBody func() bool
	lifeDone, bodyDone chan struct{}
	ctx                context.Context
	cancel             context.CancelFunc
	body               io.ReadCloser
	conn               net.Conn
}
type Handler struct {
	o       Options
	roles   *access.RoleChecker
	life    context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	closed  bool
	leases  map[*lease]struct{}
	workers sync.WaitGroup
}

func New(parent context.Context, o Options) (*Handler, error) {
	if parent == nil || o.Store == nil || o.Registry == nil || o.Pool == nil || o.Sessions == nil || o.Resolve == nil || o.Authenticate == nil || o.Authorize == nil || o.Protected == nil || o.DataDir == "" {
		return nil, errors.New("LSP routes require actual state, policy, captured registry, sessions, protected paths, pool and lifetime")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	life, cancel := context.WithCancel(parent)
	return &Handler{o: o, roles: access.NewRoleChecker(o.Store), life: life, cancel: cancel, leases: map[*lease]struct{}{}}, nil
}
func installWorkspace(path string) (string, bool) {
	p := strings.Split(path, "/")
	if len(p) != 7 || p[1] != "api" || p[2] != "v1" || p[3] != "workspaces" || p[5] != "lsp" || p[6] != "install" || p[4] == "" {
		return "", false
	}
	id, e := url.PathUnescape(p[4])
	return id, e == nil
}
func (h *Handler) Handles(r *http.Request) bool {
	_, install := installWorkspace(r.URL.EscapedPath())
	path := r.URL.EscapedPath()
	return install || path == "/api/v1/lsp/capabilities" || path == "/ws/lsp" || isDocumentLookupPath(path)
}
func (h *Handler) admit(w http.ResponseWriter, r *http.Request) (*lease, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.life.Err() != nil {
		return nil, false
	}
	ctx, cancel := context.WithCancel(r.Context())
	l := &lease{ctx: ctx, cancel: cancel, body: r.Body, writer: w, lifeDone: make(chan struct{}), bodyDone: make(chan struct{})}
	l.stopLife = context.AfterFunc(h.life, func() { defer close(l.lifeDone); cancel() })
	l.stopBody = context.AfterFunc(ctx, func() { defer close(l.bodyDone); h.closeLeaseIO(l) })
	h.leases[l] = struct{}{}
	h.workers.Add(1)
	return l, true
}
func (h *Handler) closeLeaseIO(l *lease) {
	l.ioOnce.Do(func() {
		_ = http.NewResponseController(l.writer).SetReadDeadline(time.Now())
		_ = http.NewResponseController(l.writer).SetWriteDeadline(time.Now())
		if l.body != nil {
			_ = l.body.Close()
		}
		h.mu.Lock()
		conn := l.conn
		h.mu.Unlock()
		if conn != nil {
			_ = conn.Close()
		}
	})
}
func (h *Handler) release(l *lease) {
	if !l.stopLife() {
		<-l.lifeDone
	}
	l.cancel()
	if !l.stopBody() {
		<-l.bodyDone
	}
	h.mu.Lock()
	delete(h.leases, l)
	h.mu.Unlock()
	h.workers.Done()
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l, ok := h.admit(w, r)
	if !ok {
		respond(w, r, 503, core.Problem{Code: "upstream", Message: "upstream: LSP routes closed"})
		return
	}
	defer h.release(l)
	r = r.WithContext(l.ctx)
	if r.URL.EscapedPath() == "/ws/lsp" {
		telemetryrequest.SelectedRoute(r, "/ws/lsp")
		h.serveWS(w, r, l)
		return
	}
	ws, install := installWorkspace(r.URL.EscapedPath())
	capabilities := r.URL.EscapedPath() == "/api/v1/lsp/capabilities"
	lookupPath := r.URL.EscapedPath()
	lookup := isDocumentLookupPath(lookupPath)
	if install {
		telemetryrequest.SelectedRoute(r, "/api/v1/workspaces/{id}/lsp/install")
	} else if capabilities {
		telemetryrequest.SelectedRoute(r, "/api/v1/lsp/capabilities")
	} else if lookup {
		telemetryrequest.SelectedRoute(r, lookupPath)
	}
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	if a.MCPOnly {
		problem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return
	}
	if e = h.o.Authorize(r, a); e != nil {
		problem(w, r, e)
		return
	}
	if a.IsScoped() {
		message := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			message = "share requires email-OTP verification"
		}
		problem(w, r, forbidden(message))
		return
	}
	if install {
		if e = access.NewGrantsRepo(h.o.Store).CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, access.Edit, "requires agents:edit"); e != nil {
			problem(w, r, e)
			return
		}
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(405)
			return
		}
		if !utf8.ValidString(ws) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
			return
		}
		h.install(w, r, a, ws)
		return
	}
	if lookup {
		if e = access.NewGrantsRepo(h.o.Store).CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, access.Edit, "requires agents:edit"); e != nil {
			problem(w, r, e)
			return
		}
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(405)
			return
		}
		h.documentLookup(w, r, a, lookupPath)
		return
	}
	if !capabilities {
		http.NotFound(w, r)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET,HEAD")
		w.WriteHeader(405)
		return
	}
	respond(w, r, 200, map[string]any{"servers": h.o.Registry.DetectAll()})
}
func forbidden(message string) error { return core.Error{Kind: core.Forbidden, Detail: message} }
func invalid(message string) error   { return core.Error{Kind: core.Invalid, Detail: message} }
func respond(w http.ResponseWriter, r *http.Request, status int, v any) {
	b, e := json.Marshal(v)
	if e != nil {
		status = 500
		b = []byte(`{"code":"internal","message":"internal: encode LSP response"}`)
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
	respond(w, r, status, p)
}
func (h *Handler) install(w http.ResponseWriter, r *http.Request, a auth.Context, wsid string) {
	values, ok := httpjson.OptionalDecode(w, r, httpjson.Schema{Name: "InstallLspReq", Fields: []httpjson.Field{{Name: "langs", Kind: httpjson.Array, Default: true, Nullable: true, Element: &httpjson.Field{Kind: httpjson.String}}}})
	if !ok {
		return
	}
	if e := h.roles.Check(r.Context(), a.EffectiveUser, wsid, auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	var langs []string
	specified := false
	if raw, ok := values["langs"]; ok && string(raw) != "null" {
		specified = true
		_ = json.Unmarshal(raw, &langs)
	}
	all := h.o.Registry.DetectAll()
	var commands []string
	if specified {
		for _, lang := range langs {
			var entry *lsp.Resolved
			for i := range all {
				if all[i].Lang == lang {
					entry = &all[i]
					break
				}
			}
			if entry == nil {
				problem(w, r, invalid(fmt.Sprintf("unknown language: '%s'", lang)))
				return
			}
			if entry.InstallCommand == nil {
				problem(w, r, invalid(fmt.Sprintf("no install command for '%s' (manual install required)", lang)))
				return
			}
			commands = append(commands, *entry.InstallCommand)
		}
	} else {
		for _, entry := range all {
			if !entry.Available && entry.InstallCommand != nil {
				commands = append(commands, *entry.InstallCommand)
			}
		}
	}
	if len(commands) == 0 {
		problem(w, r, invalid("no languages need installation (all available, or no install commands)"))
		return
	}
	seen := map[string]bool{}
	var unique []string
	for _, cmd := range commands {
		if !seen[cmd] {
			seen[cmd] = true
			unique = append(unique, cmd)
		}
	}
	ws, e := workspaces.New(h.o.Store).Get(r.Context(), wsid)
	if e != nil {
		problem(w, r, e)
		return
	}
	provider, title := "shell", "Install language servers"
	session, e := h.o.Sessions.Create(r.Context(), ws, a.EffectiveUser.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title}, nil)
	if e != nil {
		problem(w, r, e)
		return
	}
	delay := 800 * time.Millisecond
	if h.o.InstallDelay != nil {
		delay = *h.o.InstallDelay
	}
	h.mu.Lock()
	if !h.closed && h.life.Err() == nil {
		h.workers.Add(1)
		go func() {
			defer h.workers.Done()
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-h.life.Done():
				return
			case <-timer.C:
			}
			if h.life.Err() == nil {
				_ = h.o.Sessions.Input(h.life, session.ID, []byte(strings.Join(unique, "; echo; ")+"\n"))
			}
		}()
	}
	h.mu.Unlock()
	respond(w, r, 200, session)
}
func (h *Handler) Close(ctx context.Context) error {
	h.mu.Lock()
	h.closed = true
	h.cancel()
	leases := make([]*lease, 0, len(h.leases))
	for l := range h.leases {
		leases = append(leases, l)
	}
	h.mu.Unlock()
	for _, l := range leases {
		l.cancel()
		h.closeLeaseIO(l)
	}
	done := make(chan struct{})
	go func() { h.workers.Wait(); close(done) }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
	}
	return h.o.Pool.Close(ctx)
}
