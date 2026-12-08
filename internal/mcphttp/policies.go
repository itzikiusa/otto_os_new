package mcphttp

import (
	"otto/internal/auth"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
)

func validateEffect(effect string) error {
	switch effect {
	case "allow", "deny", "require_approval", "require_dry_run":
		return nil
	default:
		return invalid("effect must be allow|deny|require_approval|require_dry_run")
	}
}
func policyInput(req mcp.CreatePolicyReq, user string) mcp.NewPolicy {
	return mcp.NewPolicy{WorkspaceID: req.WorkspaceID, Name: req.Name, Enabled: req.Enabled, Priority: req.Priority, Match: req.MatchJSON, Effect: req.Effect, Reason: req.Reason, CreatedBy: user}
}
func (h *Handler) createPolicy(c *call) (any, error) {
	var req mcp.CreatePolicyReq
	if err := decode(c, mcp.CreatePolicyReqSchema, &req); err != nil {
		return nil, err
	}
	if err := validateEffect(req.Effect); err != nil {
		return nil, err
	}
	return mcprepo.NewPolicies(h.options.Store).Create(c.r.Context(), policyInput(req, c.a.EffectiveUser.ID))
}
func (h *Handler) updatePolicy(c *call) (any, error) {
	var req mcp.UpdatePolicyReq
	if err := decode(c, mcp.UpdatePolicyReqSchema, &req); err != nil {
		return nil, err
	}
	if req.Effect != nil {
		if err := validateEffect(*req.Effect); err != nil {
			return nil, err
		}
	}
	return mcprepo.NewPolicies(h.options.Store).Update(c.r.Context(), c.params["id"], mcprepo.PolicyPatch{Name: req.Name, Enabled: req.Enabled, Priority: req.Priority, Match: req.MatchJSON, Effect: req.Effect, Reason: req.Reason})
}
func (h *Handler) deletePolicy(c *call) (any, error) {
	if err := mcprepo.NewPolicies(h.options.Store).Delete(c.r.Context(), c.params["id"]); err != nil {
		return nil, err
	}
	return emptyStatus(204), nil
}
func (h *Handler) exportPolicies(c *call) (any, error) {
	rows, err := mcprepo.NewPolicies(h.options.Store).List(c.r.Context(), nil)
	if err != nil {
		return nil, err
	}
	return map[string]any{"version": 1, "policies": rows}, nil
}
func (h *Handler) importPolicies(c *call) (any, error) {
	var req mcp.ImportPoliciesReq
	if err := decode(c, mcp.ImportPoliciesReqSchema, &req); err != nil {
		return nil, err
	}
	for _, policy := range req.Policies {
		if err := validateEffect(policy.Effect); err != nil {
			return nil, err
		}
	}
	repo := mcprepo.NewPolicies(h.options.Store)
	// Source validates every effect first, then deletes/creates sequentially.
	// It does not promise a transaction across a replace import's whole batch.
	if req.Replace {
		rows, err := repo.List(c.r.Context(), nil)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if err = repo.Delete(c.r.Context(), row.ID); err != nil {
				return nil, err
			}
		}
	}
	created := 0
	for _, policy := range req.Policies {
		if _, err := repo.Create(c.r.Context(), policyInput(policy, c.a.EffectiveUser.ID)); err != nil {
			return nil, err
		}
		created++
	}
	return map[string]any{"imported": created, "replaced": req.Replace}, nil
}
func (h *Handler) evaluatePolicy(c *call) (any, error) {
	var req mcp.EvaluateReq
	if err := decode(c, mcp.EvaluateReqSchema, &req); err != nil {
		return nil, err
	}
	server, err := h.registry.Get(c.r.Context(), req.ServerID)
	if err != nil {
		return nil, err
	}
	if err = c.requireWS(server.WorkspaceID, auth.Viewer); err != nil {
		return nil, err
	}
	return h.options.Service.EvaluatePreview(c.r.Context(), req.ServerID, req.Tool, req.WorkspaceID)
}
