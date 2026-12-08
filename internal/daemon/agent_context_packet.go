package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/redact"
	"otto/internal/resourceaccess"
	"otto/internal/serdejson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// This owner implements the session injection family, not MCP's workspace
// code-search packet. HTTP and delayed inputs join before the borrowed manager.
type agentPacketManager interface {
	Get(context.Context, string) (sessionmodel.Session, error)
	Input(context.Context, string, []byte) error
}
type agentPacketRuntime struct {
	manager   agentPacketManager
	resolve   func(*http.Request) (auth.Context, error)
	policy    authRoutePolicy
	roles     *access.RoleChecker
	resources *resourceaccess.Checker
	http      *borrowedHTTP
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	closed    bool
	jobs      sync.WaitGroup
	once      sync.Once
}

func composeAgentPackets(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager) (*agentPacketRuntime, error) {
	if parent == nil || store == nil || !tokens.UsesStore(store) || policy.store != store || !policy.grants.UsesStore(store) || manager == nil || !manager.UsesStore(store) {
		return nil, errors.New("agent packets require actual shared Store, auth, grants and session manager")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	owner := &agentPacketRuntime{manager: manager, resolve: productHTTPResolve(tokens), policy: policy, roles: access.NewRoleChecker(store), resources: resourceaccess.New(store), ctx: ctx, cancel: cancel}
	owner.http, e = newBorrowedHTTP(ctx, http.HandlerFunc(owner.serve))
	if e != nil {
		cancel()
		return nil, e
	}
	return owner, nil
}
func agentPacketRoute(path string) (ws, sid, action, pattern string, ok bool) {
	parts := strings.Split(path, "/")
	if len(parts) != 9 || parts[1] != "api" || parts[2] != "v1" || parts[3] != "workspaces" || parts[4] == "" || parts[5] != "agents" || parts[6] == "" || parts[7] != "context-packet" || (parts[8] != "preview" && parts[8] != "send") {
		return
	}
	return parts[4], parts[6], parts[8], "/api/v1/workspaces/{wid}/agents/{sid}/context-packet/" + parts[8], true
}
func dispatchAgentPackets(next http.Handler, owner *agentPacketRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, _, pattern, ok := agentPacketRoute(r.URL.EscapedPath()); ok && owner != nil {
			telemetryrequest.SelectedRoute(r, pattern)
			owner.http.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (h *agentPacketRuntime) Close() {
	if h == nil {
		return
	}
	h.once.Do(func() {
		h.mu.Lock()
		h.closed = true
		h.cancel()
		h.mu.Unlock()
		h.http.Close()
		h.jobs.Wait()
	})
}
func (h *agentPacketRuntime) session(ctx context.Context, a auth.Context, sid string) (sessionmodel.Session, error) {
	row, e := h.manager.Get(ctx, sid)
	if e != nil {
		return row, e
	}
	if e = h.resources.Check(ctx, a.EffectiveUser, row); e != nil {
		return row, e
	}
	if !access.SessionOwnerOrAdmin(ctx, h.roles, a.EffectiveUser, row.WorkspaceID, row.CreatedBy) {
		return row, forbidden("not the session owner or a workspace admin")
	}
	return row, nil
}

var agentPacketSchema = httpjson.Schema{Name: "ContextPacketReq", Fields: []httpjson.Field{{Name: "kind", Kind: httpjson.Enum, Required: true, Variants: []string{"api", "db", "broker"}}, {Name: "payload", Kind: httpjson.Value, Required: true}}}

func agentPacketText(kind string, value any) (string, error) {
	raw, e := orderedjson.Marshal(value)
	if e != nil {
		return "", e
	}
	var pretty bytes.Buffer
	if e = json.Indent(&pretty, raw, "", "  "); e != nil {
		return "", e
	}
	label := map[string]string{"api": "api_response", "db": "db_result", "broker": "broker_message"}[kind]
	return "```context:" + label + "\n" + pretty.String() + "\n```", nil
}
func (h *agentPacketRuntime) serve(w http.ResponseWriter, r *http.Request) {
	fail := func(e error) { status, p := core.AsProblem(e); writeJSON(w, r, status, p) }
	ws, sid, action, pattern, _ := agentPacketRoute(r.URL.EscapedPath())
	a, e := h.resolve(r)
	if e != nil {
		fail(e)
		return
	}
	if !scratchPathAllowed(r.URL.EscapedPath()) {
		w.WriteHeader(404)
		return
	}
	if a.MCPOnly {
		fail(forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return
	}
	if !agentpolicy.ReadOnlyRouteAllowed(r.Method, pattern) {
		if e = h.policy.managedWrite(r, a); e != nil {
			fail(e)
			return
		}
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		fail(forbidden(detail))
		return
	}
	if e = h.policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, access.Edit, "requires agents:edit"); e != nil {
		fail(e)
		return
	}
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	for i, p := range []*string{&ws, &sid} {
		v, err := url.PathUnescape(*p)
		if err != nil || !utf8.ValidString(v) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+[]string{"wid", "sid"}[i]+"`")
			return
		}
		*p = v
	}
	fields, ok := httpjson.Decode(w, r, agentPacketSchema)
	if !ok {
		return
	}
	kind, e := serdejson.ParseEnum(fields["kind"], []string{"api", "db", "broker"})
	if e != nil {
		fail(e)
		return
	}
	payload, e := orderedjson.Decode(fields["payload"])
	if e != nil {
		fail(e)
		return
	}
	row, e := h.manager.Get(r.Context(), sid)
	if e != nil {
		fail(e)
		return
	}
	if row.WorkspaceID != ws {
		fail(core.Error{Kind: core.NotFound, Detail: "session not found in workspace"})
		return
	}
	if e = h.resources.Check(r.Context(), a.EffectiveUser, row); e != nil {
		fail(e)
		return
	}
	if !access.SessionOwnerOrAdmin(r.Context(), h.roles, a.EffectiveUser, row.WorkspaceID, row.CreatedBy) {
		e = forbidden("not the session owner or a workspace admin")
	}
	if e != nil {
		fail(e)
		return
	}
	result := redact.RedactJSON(payload)
	text, e := agentPacketText(kind, result.Value)
	if e != nil {
		fail(e)
		return
	}
	if action == "preview" {
		writeJSON(w, r, 200, struct {
			Redacted   any                   `json:"redacted"`
			Redactions []redact.RedactionHit `json:"redactions"`
			Size       int                   `json:"size_bytes"`
		}{result.Value, result.Hits, len(text)})
		return
	}
	// Admission and Close synchronize Add/Wait. Use the owner lifetime, carrying
	// credential authority but never the HTTP cancellation that follows response.
	ctx := auth.CarryRequestCredential(r.Context(), h.ctx)
	h.mu.Lock()
	if h.closed || h.ctx.Err() != nil {
		h.mu.Unlock()
		fail(core.Error{Kind: core.Upstream, Detail: "agent packet service shutting down"})
		return
	}
	h.jobs.Add(1)
	h.mu.Unlock()
	go func() {
		defer h.jobs.Done()
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		target, err := h.session(ctx, a, sid)
		if err != nil {
			return
		}
		if err := h.sendPacketContext(ctx, r, a, target, text+"\n"); err != nil && ctx.Err() == nil {
			slog.Warn("context-packet write failed", "session", sid, "error", err)
		}
	}()
	writeJSON(w, r, 200, struct {
		OK         bool                  `json:"ok"`
		Size       int                   `json:"size_bytes"`
		Redactions []redact.RedactionHit `json:"redactions"`
	}{true, len(text), result.Hits})
}
