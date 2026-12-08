package channels

import "testing"

// Production ottod links otto-server -> otto-design, whose serde_json dependency
// explicitly enables preserve_order. The source relay takes obj.iter().next();
// JSON object insertion order therefore selects the displayed MCP first param.
func TestIndependentMirrorMCPFirstParameterUsesProductionInsertionOrder(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"first-string", `{"z":"first","a":"second"}`, "⚙️ action (mcp): first"},
		{"first-non-string", `{"z":1,"a":"second"}`, "⚙️ action (mcp): mcp__fixture__action"},
		{"duplicate-first-position-last-value", `{"z":"first","a":"second","z":"last"}`, "⚙️ action (mcp): last"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"message":{"role":"assistant","content":[{"type":"tool_use","name":"mcp__fixture__action","input":` + tc.input + `}]}}`
			got := newRelayParser("claude", "").parse(raw)
			if len(got) != 1 || got[0].Kind != "tool" || got[0].Display != tc.want {
				t.Fatalf("source expected %q, got %#v", tc.want, got)
			}
		})
	}
}
