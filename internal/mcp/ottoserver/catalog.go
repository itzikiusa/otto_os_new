package ottoserver

import (
	"context"
	"otto/internal/auth"
	"otto/internal/mcp/caller"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/uibridge"
	"otto/internal/mcp/uicommands"
	"otto/internal/orderedjson"
	"slices"
	"strings"
)

// List is the source mcp_tools_list projection for the HTTP JSON-RPC adapter.
// Introspection intentionally ignores the master switch and the session grant;
// execution retains both independent gates. The host checks endpoint access.
func (r *Runtime) List(ctx context.Context, credential auth.Context) []any {
	enabled := r.enabledTools(ctx)
	out := []any{}
	for _, spec := range outward.ToolSpecs() {
		name, _ := spec["name"].(string)
		bare := strings.TrimPrefix(name, "otto.")
		if !slices.Contains(enabled, bare) {
			continue
		}
		if credential.MCPScope != nil && credential.MCPScope.DenyReason(bare, outward.ToolIsMutating(bare), nil) != nil {
			continue
		}
		out = append(out, object("name", name, "description", spec["description"], "inputSchema", spec["inputSchema"]))
	}
	return out
}

// Call satisfies outward.OutwardTools and preserves the source HTTP entry's
// no-dry-run/no-approval-wait behavior. The stdio legacy wrapper is separate.
func (r *Runtime) Call(ctx context.Context, credential auth.Context, tool string, args any) (any, error) {
	return r.Invoke(ctx, credential, tool, args, false, nil)
}
func (r *Runtime) InvokeLegacy(ctx context.Context, credential auth.Context, tool string, args any, dryRun bool, waitSeconds *uint64) (any, error) {
	value, e := r.Invoke(ctx, credential, tool, args, dryRun, waitSeconds)
	if e != nil {
		return nil, e
	}
	if uicommands.IsUITool(strings.TrimPrefix(tool, "otto.")) {
		if sid := caller.CallingSession(credential); sid != nil {
			if out, ok := value.(*orderedjson.Object); ok {
				granted := false
				if session, e := r.options.Sessions.Get(ctx, *sid); e == nil {
					meta, _ := orderedjson.Decode(session.Meta)
					state := uibridge.GrantState(meta)
					granted = state != nil && *state
				}
				out.Set("ui_granted", granted)
			}
		}
	}
	return value, nil
}

var _ outward.OutwardTools = (*Runtime)(nil)
