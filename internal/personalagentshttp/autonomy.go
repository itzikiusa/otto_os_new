package personalagentshttp

import (
	"golang.org/x/sys/unix"
	"net/http"
	"otto/internal/assistantdocs"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/personalagents"
	"otto/internal/personalagentsrepo"
	"otto/internal/sessionsrepo"
	"strings"
	"unicode/utf8"
)

func clipSummary(s string) string {
	if len(s) <= personalagentsrepo.FeedSummaryChars {
		return s
	}
	n := personalagentsrepo.FeedSummaryChars
	for n > 0 && !utf8.ValidString(s[:n]) {
		n--
	}
	return s[:n] + "…"
}
func (h *Handler) autonomyRoute(w http.ResponseWriter, r *http.Request, a auth.Context, op string, p map[string]string) (any, error, bool) {
	ctx := r.Context()
	id := p["id"]
	repo := h.o.Agents
	switch op {
	case "autonomy":
		if _, e := h.load(ctx, a, id, auth.Viewer); e != nil {
			return nil, e, false
		}
		v, e := repo.Autonomy(ctx, id)
		return v, e, false
	case "save-autonomy":
		m, ok := decode(w, r, saveAutonomySchema)
		if !ok {
			return nil, nil, true
		}
		in, e := decodeAutonomy(m)
		if e != nil {
			return nil, e, false
		}
		agent, e := h.load(ctx, a, id, auth.Editor)
		if e != nil {
			return nil, e, false
		}
		current, e := repo.Autonomy(ctx, id)
		if e != nil {
			return nil, e, false
		}
		becomesPrimary := in.Primary != nil && *in.Primary && !current.Primary
		next, e := mergeAutonomy(current, in)
		if e != nil {
			return nil, e, false
		}
		if e = h.requireOwner(ctx, a, agent, ownerAutonomyChanges(current, next)); e != nil {
			return nil, e, false
		}
		if e = repo.SaveAutonomy(ctx, id, next); e != nil {
			return nil, e, false
		}
		h.o.AgentPolicy.InvalidateAutonomy(id)
		if becomesPrimary {
			others, e := repo.ListByWorkspace(ctx, agent.WorkspaceID)
			if e != nil {
				return nil, e, false
			}
			for _, other := range others {
				if other.ID == id {
					continue
				}
				cfg, e := repo.Autonomy(ctx, other.ID)
				if e != nil {
					return nil, e, false
				}
				if cfg.Primary {
					cfg.Primary = false
					if e = repo.SaveAutonomy(ctx, other.ID, cfg); e != nil {
						return nil, e, false
					}
					h.o.AgentPolicy.InvalidateAutonomy(other.ID)
				}
			}
		}
		return next, nil, false
	case "goal-run":
		agent, e := h.load(ctx, a, id, auth.Editor)
		if e != nil {
			return nil, e, false
		}
		v, e := h.o.Engine.SpawnProactive(ctx, agent, p["goal_id"])
		return v, e, false
	case "activity":
		q, ok := parseQuery(w, r, map[string]string{"after_seq": "u64", "runs": "bool", "epoch": "string"})
		if !ok {
			return nil, nil, true
		}
		if _, e := h.load(ctx, a, id, auth.Viewer); e != nil {
			return nil, e, false
		}
		var current *personalagentsrepo.PersonalAgentRun
		var runs []personalagentsrepo.PersonalAgentRun
		include := q.boolean("runs") == nil || *q.boolean("runs")
		if include {
			var e error
			runs, e = repo.ListRunsForFeed(ctx, id, 20)
			if e != nil {
				return nil, e, false
			}
			for i := range runs {
				runs[i].Summary = clipSummary(runs[i].Summary)
				if current == nil && runs[i].Status == "running" {
					copy := runs[i]
					current = &copy
				}
			}
		} else {
			var e error
			current, e = repo.RunningRun(ctx, id)
			if e != nil {
				return nil, e, false
			}
			if current != nil {
				current.Summary = clipSummary(current.Summary)
			}
		}
		var status any
		if current != nil && current.SessionID != nil {
			if s, e := sessionsrepo.New(h.store).Get(ctx, *current.SessionID); e == nil {
				status = s.Status
			}
		}
		activity := h.o.AgentPolicy.Activity()
		after, hasAfter := q.unsigned["after_seq"]
		valid := hasAfter && activity.CursorIsCurrent(after, q.str("epoch"))
		items := activity.Recent(id, 100)
		if valid {
			items = activity.RecentAfter(id, after, 100)
		}
		waiting := activity.WaitingApprovalIDs(id)
		waitingItems := activity.Recent(id, 200)
		rows, e := h.approvals.GetMany(ctx, waiting)
		if e != nil {
			rows = nil
		}
		approvals := []any{}
		for _, aid := range waiting {
			for _, row := range rows {
				if row.ID != aid {
					continue
				}
				for _, item := range waitingItems {
					if item.ApprovalID != nil && *item.ApprovalID == aid {
						approvals = append(approvals, object("approval_id", aid, "tool", item.Tool, "at", item.At, "status", row.Status, "title", row.Title, "detail", row.Detail, "risk_label", row.RiskLabel))
						break
					}
				}
				break
			}
		}
		seq := uint64(0)
		if valid {
			seq = after
		}
		if len(items) > 0 {
			seq = items[0].Seq
		}
		return object("now", object("run", current, "session_status", status), "items", items, "approvals", approvals, "runs", runs, "seq", seq, "epoch", h.o.BootID, "reset", hasAfter && !valid), nil, false
	case "memories":
		agent, e := h.load(ctx, a, id, auth.Viewer)
		if e != nil {
			return nil, e, false
		}
		root, e := h.o.Engine.AgentDirectory(agent)
		if e != nil {
			return nil, e, false
		}
		doc, e := assistantdocs.ReadMemory(root)
		if e != nil {
			return nil, e, false
		}
		return object("version", doc.Version, "exists", doc.Exists, "path", doc.Path, "items", assistantdocs.ParseItems(doc.Content)), nil, false
	case "edit-memory":
		m, ok := decode(w, r, memoryEditSchema)
		if !ok {
			return nil, nil, true
		}
		agent, e := h.load(ctx, a, id, auth.Editor)
		if e != nil {
			return nil, e, false
		}
		if e = h.requireOwner(ctx, a, agent, []string{"memory"}); e != nil {
			return nil, e, false
		}
		root, e := h.o.Engine.AgentDirectory(agent)
		if e != nil {
			return nil, e, false
		}
		doc, e := assistantdocs.ReadMemory(root)
		if e != nil {
			return nil, e, false
		}
		version := stringValue(m, "version", "")
		if doc.Version != version {
			return nil, core.Error{Kind: core.Conflict, Detail: "the agent's memory changed since you opened it — reload and try again"}, false
		}
		line, _ := parseUintRaw(m["line"])
		next, e := assistantdocs.EditItem(doc.Content, int(line), stringValue(m, "raw", ""), httpString(m, "text"))
		if e != nil {
			return nil, e, false
		}
		saved, e := assistantdocs.SaveMemory(root, version, next)
		if e != nil {
			return nil, e, false
		}
		return object("version", saved.Version, "exists", saved.Exists, "path", saved.Path, "items", assistantdocs.ParseItems(saved.Content)), nil, false
	case "reset":
		m, ok := decode(w, r, resetSchema)
		if !ok {
			return nil, nil, true
		}
		agent, e := h.load(ctx, a, id, auth.Editor)
		if e != nil {
			return nil, e, false
		}
		if strings.TrimSpace(stringValue(m, "confirm", "")) != strings.TrimSpace(agent.Name) {
			return nil, invalid("type the agent's name to confirm the reset"), false
		}
		claim := personalagents.ClaimIdle(agent.ID)
		if claim == nil {
			return nil, core.Error{Kind: core.Conflict, Detail: "a run of this agent is in progress — stop it first"}, false
		}
		defer claim.Release()
		// Validate existing memory before any saved state is removed.
		root, e := h.o.Engine.AgentDirectory(agent)
		if e != nil {
			return nil, e, false
		}
		if _, e = assistantdocs.ReadMemory(root); e != nil {
			return nil, e, false
		}
		if sid := agent.ChatSessionID; sid != nil && *sid != "" {
			_ = h.o.Manager.KillSession(ctx, *sid)
		}
		reports, e := repo.ResetAgent(ctx, id)
		if e != nil {
			return nil, e, false
		}
		for _, path := range reports {
			_ = unix.Unlink(path)
		}
		// Resolve and read again so the reseed uses the current memory version.
		root, e = h.o.Engine.AgentDirectory(agent)
		if e != nil {
			return nil, e, false
		}
		doc, e := assistantdocs.ReadMemory(root)
		if e != nil {
			return nil, e, false
		}
		if _, e = assistantdocs.SaveMemory(root, doc.Version, personalagents.SeedNotes(agent.Name)); e != nil {
			return nil, e, false
		}
		cfg, e := repo.Autonomy(ctx, id)
		if e != nil {
			return nil, e, false
		}
		for i := range cfg.Goals {
			cfg.Goals[i].LastRunAt = nil
		}
		if e = repo.SaveAutonomy(ctx, id, cfg); e != nil {
			return nil, e, false
		}
		h.o.AgentPolicy.InvalidateAutonomy(id)
		h.o.AgentPolicy.Activity().Clear(id)
		return okObject(), nil, false
	}
	panic("unmatched personal agent autonomy operation")
}
