//go:build (darwin || linux) && cgo

package orchestrator

import (
	"context"
	"testing"
)

func TestRealPlannerOrchestrateOptimizeAndFallback(t *testing.T) {
	for _, mode := range []string{"planner", "planner-optimize-error", "planner-bad"} {
		t.Run(mode, func(t *testing.T) {
			runner, root, cwd := privateRunner(t, mode)
			o := NewOrchestrator(runner)
			focused := "focused-id"
			req := OrchestrateRequest{Text: "original request", Optimize: true, AIFallback: true, FocusedSessionID: &focused}
			result, e := o.Orchestrate(context.Background(), req, Context{CWD: cwd, AvailableProviders: []string{"grok"}})
			if e != nil {
				t.Fatal(e)
			}
			if mode == "planner-bad" {
				if len(result.Plan) != 1 || result.Plan[0].Kind != RunCommand || result.Plan[0].SessionID != focused || result.Plan[0].Text != req.Text {
					t.Fatal(result)
				}
			} else if len(result.Plan) != 1 || result.Plan[0].Kind != SpawnSessions || result.Plan[0].Provider != "grok" || result.Plan[0].Count != 2 {
				t.Fatal(result)
			}
			if mode == "planner-optimize-error" {
				if result.OptimizedText != nil {
					t.Fatal(result)
				}
			} else if result.OptimizedText == nil || *result.OptimizedText != "rewritten prompt" {
				t.Fatal(result)
			}
			if len(attempts(t, root)) != 2 {
				t.Fatal("optimize/planner must each be an actual fresh PTY")
			}
		})
	}
}
func TestRealPlannerWithoutFocusedFallbackReturnsFailure(t *testing.T) {
	runner, _, cwd := privateRunner(t, "planner-bad")
	o := NewOrchestrator(runner)
	if _, e := o.Orchestrate(context.Background(), OrchestrateRequest{Text: "x", AIFallback: true}, Context{CWD: cwd}); e == nil {
		t.Fatal("missing focused fallback succeeded")
	}
}
