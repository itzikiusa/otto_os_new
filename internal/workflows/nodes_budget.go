package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/usage/budget"
	"strings"
)

// unsignedParam retains serde_json::Value::as_u64: floating values, negative
// zero, strings and null use the fallback rather than Go numeric coercion.
func unsignedParam(raw json.RawMessage, key string, fallback uint64) uint64 {
	v := bindingFields(raw)[key]
	if len(v) == 0 || v[0] < '0' || v[0] > '9' {
		return fallback
	}
	var n uint64
	if json.Unmarshal(v, &n) != nil {
		return fallback
	}
	return n
}
func (s *Service) executeBudgetGate(ctx context.Context, runID string, node Node) (json.RawMessage, []string, error) {
	checker, ok := s.o.Budget.(*budget.Service)
	if !ok || checker == nil {
		return nil, nil, invalid("workflow budget_gate requires the actual usage budget service")
	}
	run, e := s.o.Store.GetRun(ctx, runID)
	if e != nil {
		return nil, nil, e
	}
	p := bindingFields(node.Params)
	provider, has := stringSpec(p, "provider")
	if !has || strings.TrimSpace(provider) == "" {
		if s.o.Providers == nil {
			return nil, nil, invalid("workflow provider resolver unavailable for implicit budget_gate provider")
		}
		s.mu.Lock()
		active := s.budgets[runID]
		s.mu.Unlock()
		resolved := false
		if active != nil {
			active.mu.Lock()
			provider = active.provider
			resolved = active.providerResolved
			active.mu.Unlock()
		}
		if !resolved {
			ws, e := s.o.Workspaces.Get(ctx, run.WorkspaceID)
			if e != nil {
				return nil, nil, e
			}
			provider = s.o.Providers.ResolveDefaultIgnoringSettingsError(ctx, &ws)
			if active != nil {
				active.mu.Lock()
				active.provider = provider
				active.providerResolved = true
				active.mu.Unlock()
			}
		}

	}
	workspace := run.WorkspaceID
	if override, ok := stringSpec(p, "workspace_id"); ok {
		workspace = override
	}
	v := checker.CheckBudget(ctx, workspace, provider)
	if v.Blocked {
		reason := "budget blocked"
		if v.Reason != nil {
			reason = *v.Reason
		}
		return nil, nil, core.Error{Kind: core.Upstream, Detail: reason}
	}
	logs := []string{"budget_gate: under budget"}
	if v.Exceeded {
		reason := ""
		if v.Reason != nil {
			reason = *v.Reason
		}
		logs = []string{fmt.Sprintf("budget_gate: exceeded (warn-only) — %s", reason)}
	}
	out := struct {
		Exceeded bool    `json:"exceeded"`
		Blocked  bool    `json:"blocked"`
		Reason   *string `json:"reason"`
	}{v.Exceeded, false, v.Reason}
	return encodeRaw(out), logs, nil
}
