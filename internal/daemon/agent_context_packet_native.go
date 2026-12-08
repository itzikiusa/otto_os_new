package daemon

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

type nativePacketManager interface {
	NativeControl(context.Context, string) (sessionmanager.NativeControlSnapshot, error)
	HumanStartNativeTurnChecked(context.Context, string, string, bool, uint64, string, func(context.Context) error) (string, error)
}

func samePacketSessionID(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
func (h *agentPacketRuntime) sendPacketContext(ctx context.Context, request *http.Request, actor auth.Context, target sessionmodel.Session, text string) error {
	var meta struct {
		AgentTransport string `json:"agent_transport"`
	}
	if target.Kind != sessionmodel.Agent || target.Provider != "codex" || json.Unmarshal(target.Meta, &meta) != nil || meta.AgentTransport != "codex_app_server" {
		return h.manager.Input(ctx, target.ID, []byte(text))
	}
	native, ok := h.manager.(nativePacketManager)
	if !ok {
		return core.Error{Kind: core.Internal, Detail: "native context packet target has no checked native control"}
	}
	control, e := native.NativeControl(ctx, target.ID)
	if e != nil {
		return e
	}
	epoch, e := strconv.ParseUint(control.Epoch, 10, 64)
	if e != nil {
		return core.Error{Kind: core.Internal, Detail: "native context packet control epoch is invalid"}
	}
	_, _, _, _, ok = agentPacketRoute(request.URL.EscapedPath())
	if !ok {
		return core.Error{Kind: core.Internal, Detail: "native context packet source route is unavailable"}
	}
	_, e = native.HumanStartNativeTurnChecked(ctx, target.ID, actor.EffectiveUser.ID, false, epoch, text, func(check context.Context) error {
		r := request.Clone(check)
		fresh, err := h.resolve(r)
		if err != nil {
			return err
		}
		if fresh.EffectiveUser.ID == "" {
			return core.Error{Kind: core.Unauthorized}
		}
		if fresh.EffectiveUser.ID != actor.EffectiveUser.ID || fresh.RealUser.ID != actor.RealUser.ID || !samePacketSessionID(fresh.ManagedSessionID, actor.ManagedSessionID) || !samePacketSessionID(fresh.MCPSessionID, actor.MCPSessionID) {
			return forbidden("context packet input credential changed")
		}
		if fresh.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		human := fresh.ManagedSessionID == nil && fresh.MCPSessionID == nil && fresh.Scope == nil
		r = r.WithContext(auth.WithRequestCredential(check, auth.RequestCredential{Agent: !human, RootWithheld: !human}))
		if err = h.policy.managedWrite(r, fresh); err != nil {
			return err
		}
		if fresh.Scope != nil {
			return forbidden("share token is scoped to a single session")
		}
		if err = h.policy.grants.CheckGlobal(r.Context(), fresh.EffectiveUser, access.Agents, access.Edit, "requires agents:edit"); err != nil {
			return err
		}
		// Preserve the original packet owner/admin+resource rule. Do not substitute
		// /message's sibling exception or invent a workspace-role requirement.
		current, err := h.session(r.Context(), fresh, target.ID)
		if err != nil {
			return err
		}
		if current.WorkspaceID != target.WorkspaceID {
			return core.Error{Kind: core.NotFound, Detail: "session not found in workspace"}
		}
		return nil
	})
	return e
}
