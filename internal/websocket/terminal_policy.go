package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/hostguard"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
)

type SessionReader interface {
	Get(context.Context, string) (sessionmodel.Session, error)
}

// ShareThrottle must be the same process store used by share verify/extend.
// A terminal authenticates before consulting it; successful auth never clears it.
type ShareThrottle interface {
	CheckShareIP(netip.Addr) time.Duration
	RecordShareFailure(netip.Addr)
}
type TerminalPolicyConfig struct {
	Authenticator Authenticator
	Roles         RoleChecker
	Sessions      SessionReader
	Throttle      ShareThrottle
	CheckResource func(context.Context, identity.User, sessionmodel.Session) error
}
type TerminalPolicy struct{ config TerminalPolicyConfig }

func NewTerminalPolicy(config TerminalPolicyConfig) (*TerminalPolicy, error) {
	if config.Authenticator == nil || config.Roles == nil || config.Sessions == nil || config.Throttle == nil || config.CheckResource == nil {
		return nil, fmt.Errorf("terminal policy requires authenticator, roles, sessions, shared throttle and resource checker")
	}
	return &TerminalPolicy{config}, nil
}

// TerminalGateError retains source overrides: resource lookup failures may
// carry an Internal problem at HTTP403, and session lookup failures use503.
type TerminalGateError struct {
	Status     int
	Problem    core.Problem
	RetryAfter uint64
	cause      error
}

func (e *TerminalGateError) Error() string { return e.Problem.Message }
func (e *TerminalGateError) Unwrap() error { return e.cause }
func (e *TerminalGateError) Write(w http.ResponseWriter) {
	if e.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.FormatUint(e.RetryAfter, 10))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.Status)
	_ = json.NewEncoder(w).Encode(e.Problem)
}
func gateError(status int, e error) *TerminalGateError {
	_, problem := core.AsProblem(e)
	return &TerminalGateError{Status: status, Problem: problem, cause: e}
}
func errorKind(e error) (core.Kind, bool) {
	var value core.Error
	if errors.As(e, &value) {
		return value.Kind, true
	}
	var pointer *core.Error
	if errors.As(e, &pointer) && pointer != nil {
		return pointer.Kind, true
	}
	return core.Internal, false
}
func requestClientIP(r *http.Request) (netip.Addr, bool) {
	if client, ok := hostguard.ClientIPFromContext(r.Context()); ok {
		return client.IP, true
	}
	host, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil {
		return netip.Addr{}, false
	}
	ip, e := netip.ParseAddr(host)
	if e != nil {
		return netip.Addr{}, false
	}
	return ip.WithZone(""), true
}

type TerminalAccess struct {
	User     identity.User
	Session  sessionmodel.Session
	CanInput bool
	Scoped   bool
	token    string
	policy   *TerminalPolicy
}

func (p *TerminalPolicy) Authorize(r *http.Request, sessionID string) (TerminalAccess, error) {
	fail := func(status int, e error) (TerminalAccess, error) { return TerminalAccess{}, gateError(status, e) }
	token, ok := TokenFromSubprotocol(r.Header)
	if !ok {
		return fail(401, core.Error{Kind: core.Unauthorized})
	}
	resolved, e := p.config.Authenticator.Authenticate(r.Context(), token)
	if e != nil {
		kind, known := errorKind(e)
		if kind == core.Internal || !known {
			return fail(503, e)
		}
		if ip, ok := requestClientIP(r); ok {
			if wait := p.config.Throttle.CheckShareIP(ip); wait > 0 {
				seconds := max(uint64(1), uint64(wait/time.Second))
				return TerminalAccess{}, &TerminalGateError{Status: 429, RetryAfter: seconds, Problem: core.Problem{Code: "too_many_requests", Message: "too many failed share-token attempts; try again later"}}
			}
			p.config.Throttle.RecordShareFailure(ip)
		}
		return fail(401, core.Error{Kind: core.Unauthorized})
	}
	session, e := p.config.Sessions.Get(r.Context(), sessionID)
	if e != nil {
		kind, _ := errorKind(e)
		status := 503
		if kind == core.NotFound {
			status = 404
		}
		return fail(status, e)
	}
	agentInput, e := agentAttachRule(resolved, session)
	if e != nil {
		return fail(403, e)
	}
	user := resolved.EffectiveUser
	canInput := false
	if scope := resolved.Scope; scope != nil {
		if scope.SessionID != sessionID {
			return fail(403, core.Error{Kind: core.Forbidden, Detail: "share token is scoped to a different session"})
		}
		if scope.OTPPending {
			return fail(403, core.Error{Kind: core.Forbidden, Detail: "share requires email-OTP verification before attaching"})
		}
		canInput = scope.Role == auth.Editor
	} else {
		if !ownerOrAdmin(r.Context(), p.config.Roles, user, session) {
			return fail(403, core.Error{Kind: core.Forbidden, Detail: "not the session owner or a workspace admin"})
		}
		canInput = p.config.Roles.Check(r.Context(), user, session.WorkspaceID, auth.Editor) == nil
	}
	canInput = canInput && agentInput
	if e = p.config.CheckResource(r.Context(), user, session); e != nil {
		return fail(403, e)
	}
	return TerminalAccess{User: user, Session: session, CanInput: canInput, Scoped: resolved.IsScoped(), token: token, policy: p}, nil
}
func ownerOrAdmin(ctx context.Context, roles RoleChecker, user identity.User, session sessionmodel.Session) bool {
	return user.IsRoot || user.ID == session.CreatedBy || roles.Check(ctx, user, session.WorkspaceID, auth.Admin) == nil
}
func agentAttachRule(resolved auth.Context, session sessionmodel.Session) (bool, error) {
	if resolved.MCPOnly {
		return false, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token cannot attach to a terminal"}
	}
	if resolved.ManagedSessionID == nil {
		return true, nil
	}
	if *resolved.ManagedSessionID != session.ID {
		return false, core.Error{Kind: core.Forbidden, Detail: "an agent session token may only attach to its own session"}
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(session.Meta, &object) != nil {
		return true, nil
	}
	return string(object["read_only"]) != "true", nil
}

// Check returns the current verdict; a live socket must permanently narrow its
// capability with &= and discard queued input on loss. Internal errors are
// indeterminate in the off-loop supervisor, not definite revocation.
func (access TerminalAccess) Check(ctx context.Context, session sessionmodel.Session) (bool, error) {
	p := access.policy
	if p == nil {
		return false, core.Error{Kind: core.Internal, Detail: "terminal access has no live policy"}
	}
	resolved, e := p.config.Authenticator.Authenticate(ctx, access.token)
	if e != nil {
		return false, e
	}
	if resolved.EffectiveUser.ID != access.User.ID || resolved.MCPOnly {
		return false, core.Error{Kind: core.Unauthorized}
	}
	agentInput, e := agentAttachRule(resolved, session)
	if e != nil {
		return false, e
	}
	canInput := false
	if scope := resolved.Scope; scope != nil {
		if scope.SessionID != session.ID || scope.OTPPending {
			return false, core.Error{Kind: core.Unauthorized}
		}
		canInput = scope.Role == auth.Editor
	} else {
		if !ownerOrAdmin(ctx, p.config.Roles, resolved.EffectiveUser, session) {
			return false, core.Error{Kind: core.Forbidden, Detail: "session access revoked"}
		}
		canInput = p.config.Roles.Check(ctx, resolved.EffectiveUser, session.WorkspaceID, auth.Editor) == nil
	}
	canInput = canInput && agentInput
	if e = p.config.CheckResource(ctx, resolved.EffectiveUser, session); e != nil {
		return false, e
	}
	return canInput, nil
}
