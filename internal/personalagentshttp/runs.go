package personalagentshttp

import (
	"context"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/personalagents"
	"otto/internal/personalagentsrepo"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
	"strings"
)

func (h *Handler) runRoute(w http.ResponseWriter, r *http.Request, a auth.Context, op string, p map[string]string) (any, error, bool) {
	ctx := r.Context()
	repo := h.o.Agents
	id := p["id"]
	switch op {
	case "run":
		m, ok := httpjson.OptionalDecode(w, r, runSchema)
		if !ok {
			return nil, nil, true
		}
		agent, e := h.load(ctx, a, id, auth.Editor)
		if e != nil {
			return nil, e, false
		}
		var schedule *personalagentsrepo.PersonalAgentSchedule
		if sid := httpString(m, "schedule_id"); sid != nil {
			s, e := repo.GetSchedule(ctx, *sid)
			if e != nil {
				return nil, e, false
			}
			if s.AgentID != agent.ID {
				return nil, invalid("schedule belongs to a different agent"), false
			}
			schedule = &s
		}
		v, e := h.o.Engine.Spawn(ctx, agent, schedule, "manual")
		return v, e, false
	case "runs":
		if _, e := h.load(ctx, a, id, auth.Viewer); e != nil {
			return nil, e, false
		}
		v, e := repo.ListRuns(ctx, id, 100)
		return v, e, false
	case "cancel":
		run, e := repo.GetRun(ctx, p["run_id"])
		if e != nil {
			return nil, e, false
		}
		if e = h.o.Policy.roles.Check(ctx, a.EffectiveUser, run.WorkspaceID, auth.Editor); e != nil {
			return nil, e, false
		}
		if run.Status != "running" || !personalagents.CancelRun(run.ID) {
			return nil, core.Error{Kind: core.Conflict, Detail: "the run is not running"}, false
		}
		return okObject(), nil, false
	case "report":
		return h.report(w, r, a, p["run_id"])
	case "chat":
		v, e := h.chat(ctx, a, id)
		return v, e, false
	}
	panic("unmatched personal agent run operation")
}
func (h *Handler) chat(ctx context.Context, a auth.Context, id string) (any, error) {
	agent, e := h.load(ctx, a, id, auth.Editor)
	if e != nil {
		return nil, e
	}
	unlock, e := chatLocks.lock(ctx, agent.ID)
	if e != nil {
		return nil, e
	}
	defer unlock()
	agent, e = h.o.Agents.Get(ctx, id)
	if e != nil {
		return nil, e
	}
	var pinned *sessionmodel.Session
	if sid := agent.ChatSessionID; sid != nil && *sid != "" {
		if s, e := h.o.Manager.Get(ctx, *sid); e == nil {
			pinned = &s
		}
	}
	if pinned != nil && pinned.CreatedBy == a.EffectiveUser.ID {
		return object("session_id", pinned.ID, "created", false), nil
	}
	if pinned != nil {
		rows, e := h.o.Manager.ListLiveByMeta(ctx, agent.WorkspaceID, nil, "personal_agent", agent.ID)
		if e == nil {
			var own *sessionmodel.Session
			for _, s := range rows {
				meta, _ := jsonValue(s.Meta).(map[string]any)
				if s.CreatedBy == a.EffectiveUser.ID && meta["personal_agent_chat"] == true && (own == nil || s.CreatedAt.After(own.CreatedAt)) {
					copy := s
					own = &copy
				}
			}
			if own != nil {
				return object("session_id", own.ID, "created", false), nil
			}
		}
	}
	notes, version, e := h.o.Agents.Context(ctx, agent.ID)
	if e != nil {
		return nil, e
	}
	cwd, e := h.o.Engine.EnsureWorkspace(ctx, agent)
	if e != nil {
		return nil, e
	}
	meta := object("source", "personal_agent", "personal_agent", agent.ID, "personal_agent_chat", true, "agent_mode", "directed", "personal_agent_context_version", version, "browser", agent.Browser)
	if model := strings.TrimSpace(agent.Model); model != "" {
		meta.Set("model", model)
	}
	raw, e := meta.MarshalJSON()
	if e != nil {
		return nil, e
	}
	ws, e := workspaces.New(h.store).Get(ctx, agent.WorkspaceID)
	if e != nil {
		return nil, e
	}
	title := "Chat: " + agent.Name
	session, e := h.o.Manager.Create(ctx, ws, a.EffectiveUser.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &agent.Provider, Title: &title, CWD: &cwd, Meta: raw}, nil)
	if e != nil {
		return nil, e
	}
	if strings.TrimSpace(notes) != "" {
		initial := personalagents.WithUserContext("Use this context for our conversation. Briefly acknowledge that you are ready, then wait for my request.", notes)
		hold := h.o.Manager.HoldForTurn(session.ID)
		accepted := h.o.Manager.SubmitPrompt(ctx, session.ID, initial)
		if !accepted {
			h.stopChat(context.WithoutCancel(ctx), session.ID)
			hold.Close()
			return nil, core.Error{Kind: core.Upstream, Detail: "The chat session did not accept its context. Try opening it again."}
		}
		hold.Close()
	}
	if pinned == nil {
		if e = h.o.Agents.SetChatSession(ctx, agent.ID, &session.ID); e != nil {
			return nil, e
		}
	}
	return object("session_id", session.ID, "created", true), nil
}
func (h *Handler) stopChat(ctx context.Context, id string) {
	s, e := h.o.Manager.Get(ctx, id)
	if e != nil || s.Status == sessionmodel.Exited || s.Status == sessionmodel.Reconnectable {
		return
	}
	if h.o.Manager.ProviderSupportsResume(s.Provider) {
		_ = h.o.Manager.Suspend(ctx, id)
	} else {
		_ = h.o.Manager.KillSession(ctx, id)
	}
}
