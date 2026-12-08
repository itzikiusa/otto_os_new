package browserhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"strconv"
)

// Existing PTY-only adapters remain valid. A native-marked target requires the
// actual checked native capability; it never falls back to terminal bytes.
type nativeBrowserSessions interface {
	NativeControl(context.Context, string) (sessionmanager.NativeControlSnapshot, error)
	HumanStartNativeTurnChecked(context.Context, string, string, bool, uint64, string, func(context.Context) error) (string, error)
}

func sameBrowserSessionID(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
func (h *AssistHandler) sendBrowserContext(ctx context.Context, request *http.Request, actor auth.Context, wid string, target sessionmodel.Session, text string) error {
	var meta struct {
		AgentTransport string `json:"agent_transport"`
	}
	if target.Kind != sessionmodel.Agent || target.Provider != "codex" || json.Unmarshal(target.Meta, &meta) != nil || meta.AgentTransport != "codex_app_server" {
		return h.o.Sessions.HumanInput(ctx, target.ID, actor.EffectiveUser.ID, false, true, []byte(text))
	}
	native, ok := h.o.Sessions.(nativeBrowserSessions)
	if !ok {
		return core.Error{Kind: core.Internal, Detail: "native browser target has no checked native control"}
	}
	control, e := native.NativeControl(ctx, target.ID)
	if e != nil {
		return e
	}
	epoch, e := strconv.ParseUint(control.Epoch, 10, 64)
	if e != nil {
		return core.Error{Kind: core.Internal, Detail: "native browser control epoch is invalid"}
	}
	// Keep this bridge's exact policy, not the raw-input or /message policy.
	pattern := ""
	for _, route := range h.routes {
		if _, ok := match(route.path, request.URL.EscapedPath()); ok {
			pattern = route.path
			break
		}
	}
	if pattern == "" {
		return core.Error{Kind: core.Internal, Detail: "native browser source route is unavailable"}
	}
	_, e = native.HumanStartNativeTurnChecked(ctx, target.ID, actor.EffectiveUser.ID, false, epoch, text, func(check context.Context) error {
		r := request.Clone(check)
		fresh, err := h.o.Reader.Resolve(r)
		if err != nil {
			return err
		}
		if fresh.EffectiveUser.ID == "" {
			return core.Error{Kind: core.Unauthorized}
		}
		if fresh.EffectiveUser.ID != actor.EffectiveUser.ID || fresh.RealUser.ID != actor.RealUser.ID || !sameBrowserSessionID(fresh.ManagedSessionID, actor.ManagedSessionID) || !sameBrowserSessionID(fresh.MCPSessionID, actor.MCPSessionID) {
			return forbidden("browser input credential changed")
		}
		if fresh.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		human := fresh.ManagedSessionID == nil && fresh.MCPSessionID == nil && fresh.Scope == nil
		r = r.WithContext(auth.WithRequestCredential(check, auth.RequestCredential{Agent: !human, RootWithheld: !human}))
		if err = h.o.Reader.Policy.Authorize(r, fresh, pattern); err != nil {
			return err
		}
		if fresh.Scope != nil {
			return forbidden("share token is scoped to a single session")
		}
		if err = access.NewGrantsRepo(h.o.Reader.Store).CheckGlobal(r.Context(), fresh.EffectiveUser, access.Browser, access.Edit, "requires browser:edit"); err != nil {
			return err
		}
		if err = h.o.Reader.Policy.Workspace(r.Context(), fresh, wid, auth.Editor); err != nil {
			return err
		}
		_, err = h.session(r.Context(), fresh, wid, target.ID)
		return err
	})
	return e
}
