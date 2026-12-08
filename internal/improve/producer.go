//go:build darwin || linux

package improve

import (
	"context"
	"fmt"
	"log/slog"
	"otto/internal/core"
	"otto/internal/orchestrator"
	"time"
)

func headlessExec(provider string) (string, []string, *string) {
	switch provider {
	case "codex":
		return "codex", []string{"exec", "--dangerously-bypass-approvals-and-sandbox", "--skip-git-repo-check"}, nil
	case "agy":
		flag := "--print"
		return "agy", []string{"--dangerously-skip-permissions"}, &flag
	default:
		return provider, []string{"-p", "--dangerously-skip-permissions"}, nil
	}
}

// RealProposalProducer uses the same interactive Claude and headless provider
// helpers as the source. It owns no duplicate process runner or daemon proxy.
type RealProposalProducer struct {
	run func(context.Context, string, string, string) (string, error)
}

func NewRealProposalProducer(o *orchestrator.Orchestrator) (*RealProposalProducer, error) {
	if o == nil {
		return nil, fmt.Errorf("improve: actual orchestrator is required")
	}
	p := &RealProposalProducer{}
	p.run = func(ctx context.Context, prompt, cwd, provider string) (string, error) {
		const timeout = 180 * time.Second
		if provider == "claude" {
			return o.RunAgent(ctx, prompt, cwd, nil, timeout)
		}
		program, args, flag := headlessExec(provider)
		return orchestrator.RunCLIExecWith(ctx, program, args, flag, prompt, cwd, timeout)
	}
	return p, nil
}
func (p *RealProposalProducer) Produce(ctx context.Context, prompt, cwd, provider string) (Proposal, error) {
	reply, err := p.run(ctx, prompt, cwd, provider)
	if err != nil {
		return Proposal{}, err
	}
	if proposal, err := ParseProposal(reply); err == nil {
		return proposal, nil
	}
	slog.Warn("self-improvement: first proposal unparseable; retrying once", "provider", provider)
	strict := prompt + "\n\nIMPORTANT: your previous reply was not valid JSON. Reply with ONLY the JSON object, no prose, no markdown fence."
	reply, err = p.run(ctx, strict, cwd, provider)
	if err != nil {
		return Proposal{}, err
	}
	proposal, err := ParseProposal(reply)
	if err != nil {
		return Proposal{}, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("analysis agent (%s) returned no valid proposal: %v", provider, err)}
	}
	return proposal, nil
}
