package sessionshttp

import (
	"context"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/sessionmanager"
)

// PlanIO borrows the exact same current authority and checked paste/submit path
// as the literal-message router. It never owns or closes the session manager.
type PlanIO struct {
	h         *handler
	actor     auth.Context
	workspace string
}

func NewPlanIO(manager *sessionmanager.Manager, policy Policy, actor auth.Context, workspace string) *PlanIO {
	return &PlanIO{h: &handler{o: Options{Manager: manager, Policy: policy}}, actor: actor, workspace: workspace}
}
func (p *PlanIO) Broadcast(ctx context.Context, text string) ([]string, error) {
	rows, e := p.h.o.Policy.InputAgents(ctx, p.actor, p.workspace)
	if e != nil {
		return nil, e
	}
	sent := []string{}
	for _, row := range rows {
		if p.h.submitSessionText(ctx, p.actor, row, text) == nil {
			sent = append(sent, row.ID)
		}
	}
	return sent, nil
}
func (p *PlanIO) RunCommand(ctx context.Context, id, text string) error {
	row, e := p.h.inputSession(ctx, p.actor, id)
	if e != nil {
		return e
	}
	if row.WorkspaceID != p.workspace {
		return core.Error{Kind: core.Forbidden, Detail: "session belongs to another workspace"}
	}
	return p.h.submitSessionText(ctx, p.actor, row, text)
}
