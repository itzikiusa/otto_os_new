package apiclientstream

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	framews "otto/internal/websocket"
	"sync"
)

type Options struct {
	Store         *state.Store
	Executor      *apiclient.Executor
	Authenticator framews.Authenticator
	Roles         *access.RoleChecker
	Grants        *access.GrantsRepo
}
type lease struct {
	ctx    context.Context
	cancel context.CancelFunc
	conn   net.Conn
}
type Handler struct {
	o        Options
	mu       sync.Mutex
	closed   bool
	leases   map[*lease]struct{}
	handlers sync.WaitGroup
}

func New(o Options) (*Handler, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Executor == nil || o.Executor.State() != o.Store || o.Authenticator == nil || !o.Roles.UsesStore(o.Store) || !o.Grants.UsesStore(o.Store) {
		return nil, errors.New("API stream requires shared executor/state/authentication/roles/grants")
	}
	return &Handler{o: o, leases: map[*lease]struct{}{}}, nil
}
func (h *Handler) admit(ctx context.Context) (*lease, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, false
	}
	ctx, cancel := context.WithCancel(ctx)
	l := &lease{ctx: ctx, cancel: cancel}
	h.leases[l] = struct{}{}
	h.handlers.Add(1)
	return l, true
}
func (h *Handler) release(l *lease) {
	l.cancel()
	h.mu.Lock()
	delete(h.leases, l)
	h.mu.Unlock()
	h.handlers.Done()
}
func (h *Handler) Close() {
	h.mu.Lock()
	h.closed = true
	for l := range h.leases {
		l.cancel()
		if l.conn != nil {
			l.conn.Close()
		}
	}
	h.mu.Unlock()
	h.handlers.Wait()
}
func plain(w http.ResponseWriter, status int, s string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	w.Write([]byte(s))
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.EscapedPath() != "/ws/api-client/stream" {
		http.NotFound(w, r)
		return
	}
	l, ok := h.admit(r.Context())
	if !ok {
		plain(w, 503, "API stream transport closed")
		return
	}
	defer h.release(l)
	r = r.WithContext(l.ctx)
	if !framews.CheckUpgrade(w, r) {
		return
	}
	wid, err := parseWorkspaceQuery(r.URL.RawQuery)
	if err != nil {
		plain(w, 400, "Failed to deserialize query string: "+err.Error())
		return
	}
	token, ok := framews.TokenFromSubprotocol(r.Header)
	if !ok {
		plain(w, 401, "missing token")
		return
	}
	a, err := h.o.Authenticator.Authenticate(l.ctx, token)
	if err != nil {
		plain(w, 401, "invalid token")
		return
	}
	if a.IsScoped() {
		plain(w, 403, "forbidden: a share-link token cannot use this endpoint")
		return
	}
	if a.MCPOnly {
		plain(w, 403, "forbidden: an mcp-restricted token cannot use this endpoint")
		return
	}
	session := a.ManagedSessionID
	if session == nil {
		session = a.MCPSessionID
	}
	if session != nil {
		row, err := sessionsrepo.New(h.o.Store).Get(l.ctx, *session)
		var meta any
		if err == nil {
			err = json.Unmarshal(row.Meta, &meta)
		}
		if err != nil || agentpolicy.MetaIsReadOnly(meta) {
			plain(w, 403, "forbidden: this agent session is read-only: it may read but not change anything")
			return
		}
	}
	cap, capErr := h.o.Grants.CapabilityOf(l.ctx, a.EffectiveUser, access.ApiClient)
	if h.o.Roles.Check(l.ctx, a.EffectiveUser, wid, auth.Editor) != nil || capErr != nil || cap < access.Edit {
		plain(w, 403, "API Client edit access is required in this workspace")
		return
	}
	c, err := framews.UpgradeProtocol(w, r, func(raw net.Conn) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.closed || l.ctx.Err() != nil {
			return false
		}
		l.conn = raw
		return true
	}, 1<<20, framews.BearerSubprotocol)
	if err != nil {
		return
	}
	defer c.Close()
	c.SetReadLimit(1 << 20)
	h.serve(l.ctx, c, wid, apiclient.Actor{UserID: a.EffectiveUser.ID, Agent: a.ManagedSessionID != nil || a.MCPSessionID != nil || a.MCPInternal || a.MCPOnly})
}
