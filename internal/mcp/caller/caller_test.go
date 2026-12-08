package caller

import (
	"otto/internal/auth"
	"testing"
)

func text(value string) *string { return &value }
func TestSourceHumanAndCallingSessionPrecedence(t *testing.T) {
	for _, tt := range []struct {
		name    string
		auth    auth.Context
		human   bool
		session string
	}{
		{"person", auth.Context{}, true, ""},
		{"agent", auth.Context{ManagedSessionID: text("managed")}, false, "managed"},
		{"internal-mcp", auth.Context{MCPSessionID: text("mcp")}, false, "mcp"},
		{"both-source-managed-first", auth.Context{ManagedSessionID: text("managed"), MCPSessionID: text("mcp")}, false, "managed"},
		{"external-mcp", auth.Context{MCPOnly: true}, false, ""},
		{"share", auth.Context{Scope: &auth.SessionScope{SessionID: "share"}}, false, ""},
		{"scope-alone-source-not-excluded", auth.Context{MCPScope: &auth.MCPScope{}}, true, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if IsHuman(tt.auth) != tt.human {
				t.Fatal("source human predicate changed")
			}
			for _, got := range []*string{CallingSession(tt.auth), SelfCallBinding(tt.auth)} {
				if tt.session == "" {
					if got != nil {
						t.Fatal("invented session binding")
					}
				} else if got == nil || *got != tt.session {
					t.Fatal("source credential class/priority changed")
				}
			}
		})
	}
}
func TestCallingSessionDoesNotExposeMutableCredentialPointer(t *testing.T) {
	credential := auth.Context{ManagedSessionID: text("source")}
	got := CallingSession(credential)
	*got = "changed"
	if *credential.ManagedSessionID != "source" {
		t.Fatal("mutable borrow escaped source credential")
	}
}
