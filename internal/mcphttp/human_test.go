package mcphttp

import (
	"otto/internal/auth"
	"testing"
)

func TestSourceHumanPredicateDoesNotInventScopeOnlyRestriction(t *testing.T) {
	t.Parallel()
	sid := "s"
	for _, tt := range []struct {
		name string
		a    auth.Context
		want bool
	}{
		{"ordinary", auth.Context{}, true}, {"scope-only-unbound", auth.Context{MCPScope: &auth.MCPScope{}, MCPInternal: true}, true},
		{"managed", auth.Context{ManagedSessionID: &sid}, false}, {"bound-mcp", auth.Context{MCPSessionID: &sid}, false}, {"restricted-mcp", auth.Context{MCPOnly: true}, false}, {"share", auth.Context{Scope: &auth.SessionScope{}}, false},
	} {
		if human(tt.a) != tt.want {
			t.Fatal(tt.name)
		}
	}
}
