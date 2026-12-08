package daemon

import (
	"context"
	"reflect"
	"testing"
	"time"

	"otto/internal/plugins/httpapi"
	"otto/internal/plugins/protocol"
)

func TestPluginCodexDefaultCompositionCapturesInputsWithoutLaunch(t *testing.T) {
	claude := httpapi.ClaudeRunnerFunc(func(context.Context, protocol.AgentRunRequest, time.Duration) (string, error) {
		t.Fatal("composition invoked an agent")
		return "", nil
	})
	selected := []string{"PATH=private-bin", "CODEX_BIN=selected-codex"}
	want := append([]string{}, selected...)
	runner := defaultPluginAgents(claude, selected, t.TempDir())
	selected[0] = "PATH=poison"
	if !reflect.DeepEqual(runner.Env, want) || runner.Claude == nil || runner.TempDir == "" {
		t.Fatal("default host lost captured inputs", runner)
	}
	empty := defaultPluginAgents(claude, []string{}, runner.TempDir)
	if empty.Env == nil || len(empty.Env) != 0 {
		t.Fatal("empty selected environment inherited host", empty.Env)
	}
}
