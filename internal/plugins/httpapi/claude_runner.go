//go:build darwin || linux

package httpapi

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/orchestrator"
	"otto/internal/plugins/protocol"
	"time"
)

// OrchestratorClaude borrows the host's existing fresh-PTY/transcript owner.
// It does not create managed sessions or own a second runner/Close lifecycle.
// The source progress-stall window and attempt/backstop policy stay in that owner.
type OrchestratorClaude struct{ service *orchestrator.Orchestrator }

func NewOrchestratorClaude(service *orchestrator.Orchestrator) (*OrchestratorClaude, error) {
	if service == nil {
		return nil, errors.New("plugin Claude adapter requires the actual shared Orchestrator")
	}
	return &OrchestratorClaude{service: service}, nil
}

func (r *OrchestratorClaude) RunPrompt(ctx context.Context, req protocol.AgentRunRequest, noProgress time.Duration) (string, error) {
	cwd := "."
	if req.Cwd != nil {
		cwd = *req.Cwd
	}
	return r.service.RunAgent(ctx, req.Prompt, cwd, req.Model, noProgress)
}

var _ ClaudeRunner = (*OrchestratorClaude)(nil)

// UsesOrchestrator reports whether this concrete plugin HTTP host borrows the
// exact supplied service. It observes immutable composition only; no turn,
// token, profile, process or endpoint is accessed.
func UsesOrchestrator(handler http.Handler, expected *orchestrator.Orchestrator) bool {
	if expected == nil {
		return false
	}
	h, ok := handler.(*Handler)
	if !ok || h == nil {
		return false
	}
	host, ok := h.o.Host.(*SQLHost)
	if !ok || host == nil {
		return false
	}
	var claude ClaudeRunner
	switch agents := host.agents.(type) {
	case HeadlessAgents:
		claude = agents.Claude
	case *HeadlessAgents:
		if agents != nil {
			claude = agents.Claude
		}
	default:
		return false
	}
	adapter, ok := claude.(*OrchestratorClaude)
	return ok && adapter != nil && adapter.service == expected
}
