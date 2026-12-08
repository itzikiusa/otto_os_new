//go:build darwin || linux

package httpapi

import (
	"context"
	"errors"
	"otto/internal/orchestrator"
	"otto/internal/plugins/protocol"
	"path/filepath"
	"strings"
	"testing"
)

func TestConcreteClaudeAdapterRejectsNilAndConstructsWithoutLaunch(t *testing.T) {
	if adapter, e := NewOrchestratorClaude(nil); e == nil || adapter != nil {
		t.Fatal("nil borrowed runtime accepted")
	}
	home := t.TempDir()
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(home, "must-not-exist-or-launch"), Home: home, Lifecycle: context.Background()})
	if e != nil {
		t.Fatal(e)
	}
	defer runner.Close()
	adapter, e := NewOrchestratorClaude(orchestrator.NewOrchestrator(runner))
	if e != nil || adapter == nil {
		t.Fatal(adapter, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if text, e := adapter.RunPrompt(ctx, protocol.AgentRunRequest{Prompt: "never launch", Model: nil}, protocol.ClaudeNoProgressWindow); text != "" || !errors.Is(e, context.Canceled) {
		t.Fatal("request cancellation not inherited", text, e)
	}
	// Closing the original concrete owner, rather than the adapter, fences turns.
	runner.Close()
	if text, e := adapter.RunPrompt(context.Background(), protocol.AgentRunRequest{Prompt: "after borrowed close"}, protocol.ClaudeNoProgressWindow); text != "" || e == nil || !strings.Contains(e.Error(), "closed") {
		t.Fatal("borrowed owner closure not inherited", text, e)
	}
}
func TestConcreteClaudeAdapterInheritsActualParentLifetime(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	home := t.TempDir()
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(home, "must-not-exist-or-launch"), Home: home, Lifecycle: parent})
	if e != nil {
		t.Fatal(e)
	}
	defer runner.Close()
	adapter, e := NewOrchestratorClaude(orchestrator.NewOrchestrator(runner))
	if e != nil {
		t.Fatal(e)
	}
	cancel()
	if text, e := (HeadlessAgents{Claude: adapter}).Run(context.Background(), protocol.AgentRunRequest{Prompt: "after daemon cancel"}); text != "" || e == nil || !strings.Contains(e.Error(), "closed") {
		t.Fatal("parent cancellation did not fence concrete adapter", text, e)
	}
}

func TestConcreteClaudeAdapterIdentityInspectionUsesOnlyActualBorrowedOwner(t *testing.T) {
	home := t.TempDir()
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(home, "must-not-launch"), Home: home, Lifecycle: context.Background()})
	if e != nil {
		t.Fatal(e)
	}
	defer runner.Close()
	shared := orchestrator.NewOrchestrator(runner)
	adapter, e := NewOrchestratorClaude(shared)
	if e != nil {
		t.Fatal(e)
	}
	handler := &Handler{o: Options{Host: NewSQLHost(nil, nil, HeadlessAgents{Claude: adapter})}}
	if !UsesOrchestrator(handler, shared) {
		t.Fatal("actual shared owner identity lost")
	}
	if UsesOrchestrator(handler, orchestrator.NewOrchestrator(runner)) || UsesOrchestrator(handler, nil) || UsesOrchestrator(nil, shared) {
		t.Fatal("unrelated or absent owner claimed")
	}
	unbound := &Handler{o: Options{Host: NewSQLHost(nil, nil, HeadlessAgents{})}}
	if UsesOrchestrator(unbound, shared) {
		t.Fatal("unavailable default claimed a real borrowed owner")
	}
}
