// Package auth owns bearer repositories and resolved credential facts; HTTP
// policies, throttles and workspace grants remain separate authorization layers.
package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/identity"
	"strings"
)

type Role string

const (
	Viewer Role = "viewer"
	Editor Role = "editor"
	Admin  Role = "admin"
)

func validRole(r Role) bool { return r == Viewer || r == Editor || r == Admin }

type SessionScope struct {
	SessionID  string `json:"session_id"`
	Role       Role   `json:"role"`
	OTPPending bool   `json:"otp_pending"`
}
type MCPScope struct {
	Tools       *[]string `json:"tools"`
	AllowWrites bool      `json:"allow_writes"`
	WorkspaceID *string   `json:"workspace_id"`
}

// MarshalJSON preserves Option<Vec<String>>: a present list always encodes
// as an array, including a nil Go backing slice representing Some(empty).
func (s MCPScope) MarshalJSON() ([]byte, error) {
	type wireScope MCPScope
	return json.Marshal(wireScope(cloneScope(s)))
}
func UnrestrictedMCPScope() MCPScope { return MCPScope{AllowWrites: true} }

// Serde rejects null for bool, duplicate known fields and non-object scopes.
// Matching that matters: external legacy MCP scope errors fall back unrestricted,
// while internal MCP scope errors must fail closed.
func (s *MCPScope) UnmarshalJSON(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	tok, e := d.Token()
	if e != nil || tok != json.Delim('{') {
		return fmt.Errorf("invalid MCP scope object")
	}
	v := MCPScope{}
	seen := map[string]bool{}
	for d.More() {
		key, e := d.Token()
		if e != nil {
			return e
		}
		k := key.(string)
		var raw json.RawMessage
		if e = d.Decode(&raw); e != nil {
			return e
		}
		if k == "tools" || k == "allow_writes" || k == "workspace_id" {
			if seen[k] {
				return fmt.Errorf("duplicate field %s", k)
			}
			seen[k] = true
		}
		switch k {
		case "tools":
			if string(raw) != "null" {
				var tools []json.RawMessage
				if e = json.Unmarshal(raw, &tools); e != nil {
					return e
				}
				out := make([]string, len(tools))
				for i, x := range tools {
					if len(x) == 0 || x[0] != '"' {
						return fmt.Errorf("invalid tool name")
					}
					if e = json.Unmarshal(x, &out[i]); e != nil {
						return e
					}
				}
				v.Tools = &out
			}
		case "allow_writes":
			if string(raw) == "null" {
				return fmt.Errorf("invalid allow_writes")
			}
			if e = json.Unmarshal(raw, &v.AllowWrites); e != nil {
				return e
			}
		case "workspace_id":
			if e = json.Unmarshal(raw, &v.WorkspaceID); e != nil {
				return e
			}
		}
	}
	if _, e = d.Token(); e != nil {
		return e
	}
	if _, e = d.Token(); e != io.EOF {
		return fmt.Errorf("trailing MCP scope data")
	}
	*s = v
	return nil
}
func (s MCPScope) DenyReason(tool string, mutating bool, workspace *string) *string {
	reason := ""
	if s.Tools != nil {
		found := false
		for _, x := range *s.Tools {
			if x == tool {
				found = true
				break
			}
		}
		if !found {
			reason = fmt.Sprintf("tool '%s' is not in this token's allowed set", tool)
			return &reason
		}
	}
	if mutating && !s.AllowWrites {
		reason = fmt.Sprintf("this token is read-only; '%s' is a mutating tool", tool)
		return &reason
	}
	if s.WorkspaceID != nil && workspace != nil && *s.WorkspaceID != *workspace {
		reason = fmt.Sprintf("this token is scoped to workspace '%s'", *s.WorkspaceID)
		return &reason
	}
	return nil
}

type Context struct {
	RealUser         identity.User
	EffectiveUser    identity.User
	Scope            *SessionScope
	MCPOnly          bool
	MCPScope         *MCPScope
	MCPInternal      bool
	MCPSessionID     *string
	ManagedSessionID *string
}

func (c Context) IsScoped() bool { return c.Scope != nil }
func Automation(user identity.User, kind string) Context {
	if strings.TrimSpace(kind) == "" {
		panic("automation kind must be named")
	}
	return Context{RealUser: user, EffectiveUser: user}
}

type RequestCredential struct {
	Agent        bool
	RootWithheld bool
}
type credentialKey struct{}

func WithRequestCredential(ctx context.Context, c RequestCredential) context.Context {
	return context.WithValue(ctx, credentialKey{}, c)
}
func RequestCredentialFrom(ctx context.Context) RequestCredential {
	if c, ok := ctx.Value(credentialKey{}).(RequestCredential); ok {
		return c
	}
	return RequestCredential{Agent: true}
}
func CarryRequestCredential(from, to context.Context) context.Context {
	return WithRequestCredential(to, RequestCredentialFrom(from))
}
func RequestIsAgent(ctx context.Context) bool  { return RequestCredentialFrom(ctx).Agent }
func RequestIsPerson(ctx context.Context) bool { return !RequestIsAgent(ctx) }
func RootAuthority(ctx context.Context, u identity.User) bool {
	return u.IsRoot && !RequestCredentialFrom(ctx).RootWithheld
}
func RootRefusal(ctx context.Context) core.Error {
	detail := "requires root"
	if RequestCredentialFrom(ctx).RootWithheld {
		detail = "an agent session's credential cannot use root authority here — a person signed in to Otto must do this"
	}
	return core.Error{Kind: core.Forbidden, Detail: detail}
}

type APITokenInfo struct {
	ID              string          `json:"id"`
	Label           *string         `json:"label"`
	TokenPrefix     string          `json:"token_prefix"`
	CreatedAt       chronotime.Time `json:"created_at"`
	LastSeenAt      chronotime.Time `json:"last_seen_at"`
	ExpiresAt       chronotime.Time `json:"expires_at"`
	SessionID       *string         `json:"session_id"`
	LegacySessionID *string         `json:"legacy_session_id"`
	SessionExists   *bool           `json:"session_exists"`
}
type MCPTokenInfo struct {
	ID          string          `json:"id"`
	UserID      string          `json:"user_id"`
	Username    string          `json:"username"`
	Label       *string         `json:"label"`
	TokenPrefix string          `json:"token_prefix"`
	Scope       MCPScope        `json:"scope"`
	CreatedAt   chronotime.Time `json:"created_at"`
	LastSeenAt  chronotime.Time `json:"last_seen_at"`
	ExpiresAt   chronotime.Time `json:"expires_at"`
}
type ShareInfo struct {
	ID          string          `json:"id"`
	SessionID   string          `json:"session_id"`
	Role        Role            `json:"role"`
	TokenPrefix string          `json:"token_prefix"`
	Label       *string         `json:"label"`
	CreatedAt   chronotime.Time `json:"created_at"`
	ExpiresAt   chronotime.Time `json:"expires_at"`
	Dormant     bool            `json:"dormant"`
}
type RotatedMCPToken struct {
	Token string
	Info  MCPTokenInfo
}
type ExtendedShareOTP struct {
	OTP            string
	RecipientEmail string
	OwnerID        string
}
type ShareOTPOutcome uint8

const (
	OTPVerified ShareOTPOutcome = iota
	OTPRejected
	OTPBurned
	OTPBusy
)

// OwnedCredential is implemented by accounts holding a user's third-party
// credential. This helper preserves the source owner-or-root boundary; route
// write authority is checked separately through RootAuthority.
type OwnedCredential interface{ OwnerID() string }

func AuthorizeOwner(account OwnedCredential, user identity.User) error {
	if account.OwnerID() != user.ID && !user.IsRoot {
		return core.Error{Kind: core.Forbidden, Detail: "not the account owner"}
	}
	return nil
}
