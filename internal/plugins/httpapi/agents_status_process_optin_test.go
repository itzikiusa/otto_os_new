package httpapi

import (
	"context"
	"os"
	"otto/internal/plugins/protocol"
	"strings"
	"testing"
)

// Root-only actual test-child process. This never invokes installed Codex.
func TestSourcePluginCodexActualFailureStatus(t *testing.T) {
	if os.Getenv("OTTO_PLUGIN_TEST_PROCESS_PARITY") != "1" {
		t.Skip("root-owned private process fixture; not counted as executed")
	}
	runner := codexFixture(t, "error")
	provider := "codex"
	result, e := runner.Run(context.Background(), protocol.AgentRunRequest{Prompt: "private status diagnostic", Provider: &provider})
	want := "upstream: codex exec failed (exit status: 5): " + strings.Repeat("é", 300)
	if result != "" || e == nil || e.Error() != want {
		t.Fatal("source actual nonzero diagnostic", result, e)
	}
	files, e := os.ReadDir(runner.TempDir)
	if e != nil || len(files) != 0 {
		t.Fatal("failed result file retained", files, e)
	}
}
