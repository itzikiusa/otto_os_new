// Package caller preserves the shared source UI/MCP credential-class helpers.
// Session metadata policy deliberately has a different precedence; callers must
// not substitute these helpers for agentpolicy's source MCP-first binding.
package caller

import "otto/internal/auth"

func IsHuman(context auth.Context) bool {
	return context.ManagedSessionID == nil && context.MCPSessionID == nil && !context.MCPOnly && !context.IsScoped()
}

// CallingSession uses source UI precedence: managed API session, then MCP.
func CallingSession(context auth.Context) *string {
	id := context.ManagedSessionID
	if id == nil {
		id = context.MCPSessionID
	}
	if id == nil {
		return nil
	}
	value := *id
	return &value
}
func SelfCallBinding(context auth.Context) *string {
	if IsHuman(context) {
		return nil
	}
	return CallingSession(context)
}
