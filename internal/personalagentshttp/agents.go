package personalagentshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/personalagents"
	"otto/internal/personalagentsrepo"
	"otto/internal/settings"
	"otto/internal/workspaces"
	"strings"
	"time"
)

func (h *Handler) load(ctx context.Context, a auth.Context, id string, role auth.Role) (personalagentsrepo.PersonalAgent, error) {
	v, e := h.o.Agents.Get(ctx, id)
	if e != nil {
		return v, e
	}
	return v, h.o.Policy.roles.Check(ctx, a.EffectiveUser, v.WorkspaceID, role)
}
func (h *Handler) requireOwner(ctx context.Context, a auth.Context, agent personalagentsrepo.PersonalAgent, changes []string) error {
	ownership := personalagents.OwnershipOf(agent, a.EffectiveUser.ID)
	if len(changes) == 0 || ownership == personalagents.Owner {
		return nil
	}
	if h.o.Policy.roles.Check(ctx, a.EffectiveUser, agent.WorkspaceID, auth.Admin) == nil {
		return nil
	}
	if ownership == personalagents.Ownerless {
		result, e := h.store.Writer.ExecContext(ctx, "UPDATE personal_agents SET created_by = ? WHERE id = ? AND (created_by IS NULL OR created_by = '')", a.EffectiveUser.ID, agent.ID)
		if e == nil {
			if n, e := result.RowsAffected(); e == nil && n == 1 {
				return nil
			}
		}
	}
	return forbidden("This agent runs as its owner; only the owner or a workspace admin can change its " + strings.Join(changes, ", ") + ".")
}
func (h *Handler) seed(ctx context.Context, workspace string) {
	s := settings.New(h.store)
	marker := "personal_agents_seeded_" + workspace
	if value, e := s.Get(ctx, marker); e == nil && value != nil {
		return
	}
	existing, e := h.o.Agents.ListByWorkspace(ctx, workspace)
	if e != nil || len(existing) != 0 {
		_ = s.Put(ctx, marker, json.RawMessage("true"))
		return
	}
	for _, p := range presetAgents(workspace) {
		a, e := h.o.Agents.Create(ctx, p.Agent)
		if e != nil {
			continue
		}
		for _, v := range p.Schedules {
			v.AgentID = a.ID
			_, _ = h.o.Agents.CreateSchedule(ctx, v)
		}
	}
	_ = s.Put(ctx, marker, json.RawMessage("true"))
}
func (h *Handler) agentRoute(w http.ResponseWriter, r *http.Request, a auth.Context, op string, p map[string]string) (any, error, bool) {
	ctx := r.Context()
	id := p["id"]
	repo := h.o.Agents
	switch op {
	case "list":
		if e := h.o.Policy.roles.Check(ctx, a.EffectiveUser, id, auth.Viewer); e != nil {
			return nil, e, false
		}
		if ws, e := workspaces.New(h.store).Get(ctx, id); e == nil && ws.Archived {
			return []personalagentsrepo.PersonalAgent{}, nil, false
		}
		h.seed(ctx, id)
		if r.URL.Query().Get("include_details") == "true" {
			rows, e := repo.ListWorkspaceDetails(ctx, id)
			if e != nil {
				return nil, e, false
			}
			out := make([]agentListItem, len(rows))
			for i := range rows {
				out[i] = agentListItem{PersonalAgent: rows[i].Agent, Autonomy: rows[i].Autonomy, Schedules: rows[i].Schedules}
			}
			return out, nil, false
		}
		v, e := repo.ListByWorkspace(ctx, id)
		return v, e, false
	case "create":
		m, ok := decode(w, r, createAgentSchema)
		if !ok {
			return nil, nil, true
		}
		if e := h.o.Policy.roles.Check(ctx, a.EffectiveUser, id, auth.Editor); e != nil {
			return nil, e, false
		}
		name := strings.TrimSpace(stringValue(m, "name", ""))
		if name == "" {
			return nil, invalid("name is required"), false
		}
		provider := stringValue(m, "provider", "")
		if e := checkProvider(provider); e != nil {
			return nil, e, false
		}
		delivery := json.RawMessage(`{"type":"none"}`)
		if v := optionalRaw(m, "delivery"); v != nil {
			delivery = *v
		}
		if e := checkDelivery(delivery); e != nil {
			return nil, e, false
		}
		if cwd := httpString(m, "cwd"); cwd != nil {
			if _, e := personalagents.ValidateAgentCWD(*cwd, h.o.Home); e != nil {
				return nil, e, false
			}
		}
		if strings.TrimSpace(provider) == "" {
			provider = "claude"
		}
		in := personalagentsrepo.NewPersonalAgentDefaults(id, name)
		in.Avatar = stringValue(m, "avatar", "")
		in.SoulMD = stringValue(m, "soul_md", "")
		in.Provider = provider
		in.Model = stringValue(m, "model", "")
		in.CWD = stringValue(m, "cwd", "")
		in.Browser = boolValue(m, "browser", false)
		in.Delivery = delivery
		in.Enabled = boolValue(m, "enabled", true)
		in.CreatedBy = &a.EffectiveUser.ID
		v, e := repo.Create(ctx, in)
		if e != nil {
			return v, e, false
		}
		if boolValue(m, "primary", false) {
			cfg := personalagentsrepo.DefaultAgentAutonomy()
			cfg.Primary = true
			if e := repo.SaveAutonomy(ctx, v.ID, cfg); e != nil {
				return v, e, false
			}
			h.o.AgentPolicy.InvalidateAutonomy(v.ID)
			if others, err := repo.ListByWorkspace(ctx, id); err == nil {
				for _, other := range others {
					if other.ID == v.ID || other.CreatedBy == nil || *other.CreatedBy != a.EffectiveUser.ID {
						continue
					}
					if ocfg, err := repo.Autonomy(ctx, other.ID); err == nil && ocfg.Primary {
						ocfg.Primary = false
						_ = repo.SaveAutonomy(ctx, other.ID, ocfg)
						h.o.AgentPolicy.InvalidateAutonomy(other.ID)
					}
				}
			}
		}
		return v, nil, false
	case "get":
		v, e := h.load(ctx, a, id, auth.Viewer)
		return v, e, false
	case "update":
		m, ok := decode(w, r, updateAgentSchema)
		if !ok {
			return nil, nil, true
		}
		in := agentUpdate(m)
		old, e := h.load(ctx, a, id, auth.Editor)
		if e != nil {
			return nil, e, false
		}
		if e = h.requireOwner(ctx, a, old, ownerOnlyChanges(old, in)); e != nil {
			return nil, e, false
		}
		if in.Provider != nil {
			if e = checkProvider(*in.Provider); e != nil {
				return nil, e, false
			}
		}
		if in.Delivery != nil {
			if e = checkDelivery(*in.Delivery); e != nil {
				return nil, e, false
			}
		}
		if in.CWD != nil {
			if _, e = personalagents.ValidateAgentCWD(*in.CWD, h.o.Home); e != nil {
				return nil, e, false
			}
		}
		resumed := !old.Enabled && in.Enabled != nil && *in.Enabled
		v, e := repo.Update(ctx, id, personalagentsrepo.PersonalAgentPatch{Name: in.Name, Avatar: in.Avatar, SoulMD: in.SoulMD, Provider: in.Provider, Model: in.Model, CWD: in.CWD, Browser: in.Browser, Delivery: in.Delivery, Enabled: in.Enabled})
		if e != nil {
			return nil, e, false
		}
		if resumed {
			_ = repo.RearmAgentSchedules(ctx, id, chronotime.Now().RFC3339())
			if rows, e := repo.ListSchedules(ctx, id); e == nil {
				for _, s := range rows {
					h.refreshNext(ctx, s)
				}
			}
		}
		return v, nil, false
	case "remove":
		_, e := h.load(ctx, a, id, auth.Editor)
		if e != nil {
			return nil, e, false
		}
		runs, e := repo.ListRuns(ctx, id, 1)
		if e != nil {
			return nil, e, false
		}
		for _, run := range runs {
			if run.Status != "running" {
				continue
			}
			if !personalagents.CancelRun(run.ID) {
				return nil, core.Error{Kind: core.Conflict, Detail: "the agent is finishing a run (saving and delivering its report) — delete it once that run has finished"}, false
			}
			for i := 0; i < 150; i++ {
				current, e := repo.GetRun(ctx, run.ID)
				if e != nil || current.Status != "running" {
					break
				}
				timer := time.NewTimer(100 * time.Millisecond)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return nil, ctx.Err(), false
				}
			}
		}
		if e = repo.Delete(ctx, id); e != nil {
			return nil, e, false
		}
		h.o.AgentPolicy.InvalidateAutonomy(id)
		return okObject(), nil, false
	}
	panic("unmatched personal agent operation")
}

type agentListItem struct {
	personalagentsrepo.PersonalAgent
	Autonomy  personalagentsrepo.AgentAutonomy           `json:"autonomy"`
	Schedules []personalagentsrepo.PersonalAgentSchedule `json:"schedules"`
}
