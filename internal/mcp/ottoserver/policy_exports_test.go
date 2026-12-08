package ottoserver

import (
	"otto/internal/mcp/outward"
	"strings"
	"testing"
)

func TestWorkspaceRulesNeverApplyExportUsesExistingPredicate(t *testing.T) {
	for _, name := range append(outward.ToolNames(), "unknown-fixture-tool") {
		tool := strings.TrimPrefix(name, "otto.")
		if got := WorkspaceRulesNeverApply(tool); got != workspaceRulesNeverApply(tool) {
			t.Fatalf("export drift for%s", tool)
		}
	}
}
