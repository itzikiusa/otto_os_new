package connectionshttp

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/secrets"
)

// PlanConnections exposes the source connection service operations to a scoped
// confirmed-plan host. It reuses normal listing/materialization/secret authority
// and borrows the same real runtime; it is not an HTTP self-call.
type PlanConnections struct{ h *handler }

func NewPlanConnections(repo *connectionsrepo.ConnectionsRepo, secret secrets.SecretStore, policy Policy, open func(context.Context, auth.Context, connectionsrepo.Connection, string, *string, *string) (json.RawMessage, error)) (*PlanConnections, error) {
	if repo == nil || secret == nil || policy == nil || open == nil {
		return nil, errors.New("plan connections require actual repository/secrets/policy/runtime")
	}
	return &PlanConnections{&handler{o: Options{Repo: repo, Secrets: secret, Policy: policy, Open: open}}}, nil
}
func (p *PlanConnections) ListFor(ctx context.Context, a auth.Context, ws string) ([]connectionsrepo.Connection, error) {
	return p.h.list(ctx, a, ws)
}
func (p *PlanConnections) OpenFor(ctx context.Context, a auth.Context, id, ws string) (string, error) {
	c, e := p.h.o.Repo.Get(ctx, id)
	if e != nil {
		return "", e
	}
	if c.WorkspaceID != nil && *c.WorkspaceID != ws {
		return "", forbidden("connection belongs to another workspace")
	}
	if e = p.h.o.Policy.Authorize(ctx, a, c, "shell"); e != nil {
		return "", e
	}
	a, e = p.h.refreshActor(ctx, a)
	if e != nil {
		return "", e
	}
	if a.EffectiveUser.Disabled {
		return "", forbidden("account disabled")
	}
	enforced, e := p.h.o.Policy.Enforced(ctx, id)
	if e != nil {
		return "", e
	}
	if !a.EffectiveUser.IsRoot && enforced && c.Kind != connectionsrepo.SSH {
		return "", forbidden("governed database/custom profiles cannot open unrestricted terminal sessions")
	}
	secret, e := p.h.fetchSecret(c)
	if e != nil {
		return "", e
	}
	raw, e := p.h.o.Open(ctx, a, c, ws, nil, secret)
	if e != nil {
		return "", e
	}
	var session struct {
		ID string `json:"id"`
	}
	if e = json.Unmarshal(raw, &session); e != nil || session.ID == "" {
		return "", core.Error{Kind: core.Internal, Detail: "invalid connection session response"}
	}
	p.h.o.Repo.StampOpened(ctx, id)
	return session.ID, nil
}
