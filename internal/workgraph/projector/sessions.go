// Package projector implements the completed sessions/trails slice of the
// source projector. It deliberately exposes no whole-workgraph Backfill API.
package projector

import (
	"context"
	"encoding/json"
	"log/slog"
	"otto/internal/activitymodel"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workgraph"
	"strings"
)

func SessionUpsert(s sessionmodel.Session) *workgraph.WorkItemUpsert {
	if s.Kind != sessionmodel.Agent || s.Archived {
		return nil
	}
	var metadata map[string]json.RawMessage
	_ = json.Unmarshal(s.Meta, &metadata)
	field := func(k string, defaultValue string) string {
		var v string
		raw, ok := metadata[k]
		if !ok || string(raw) == "null" || json.Unmarshal(raw, &v) != nil {
			return defaultValue
		}
		return v
	}
	kind, owner, actor := workgraph.KindSession, s.CreatedBy, workgraph.ActorUser
	switch field("source", "") {
	case "channel":
		kind = workgraph.KindExternalTrigger
		owner = field("channel", "channel")
		actor = workgraph.ActorIntegration
	case "", "user":
	default:
		return nil
	}
	title := s.Title
	if strings.TrimSpace(title) == "" {
		title = s.Provider + " session"
	}
	cwd := s.CWD
	summary := s.Provider + " session · " + s.CWD
	return &workgraph.WorkItemUpsert{WorkspaceID: s.WorkspaceID, Kind: kind, SourceID: s.ID, Title: title, Status: workgraph.FromSource(kind, string(s.Status)), Owner: &owner, OwnerKind: actor, RepoID: &cwd, RiskLevel: workgraph.Risk(kind, title), ContextSummary: &summary}
}
func sessionArtifact(item workgraph.WorkItem, s sessionmodel.Session) workgraph.NewArtifact {
	ref := s.ID
	payload, _ := json.Marshal(map[string]string{"session_id": s.ID})
	return workgraph.NewArtifact{WorkItemID: item.ID, WorkspaceID: s.WorkspaceID, Kind: workgraph.ArtifactSession, Title: "Open session", Reference: &ref, Payload: payload}
}
func (p *SessionProjector) upsertSession(ctx context.Context, s sessionmodel.Session) {
	up := SessionUpsert(s)
	if up == nil {
		return
	}
	item, created, e := p.service.RecordCreated(ctx, *up)
	if e != nil {
		slog.Debug("workgraph upsert_session", "error", e)
		return
	}
	if created {
		_, _ = p.service.AddArtifact(ctx, sessionArtifact(item, s))
	}
}
func (p *SessionProjector) handleEvent(ctx context.Context, event events.Event) {
	switch event := event.(type) {
	case events.SessionCreated:
		p.upsertSession(ctx, event.Session)
	case events.SessionStatus:
		_ = p.service.SetStatusBySession(ctx, event.WorkspaceID, event.SessionID, string(event.Status))
	case events.SessionRemoved:
		_ = p.service.SetStatusBySession(ctx, event.WorkspaceID, event.SessionID, "exited")
	case events.TrailAppended:
		p.ingestTrail(ctx, event.WorkspaceID, event.SessionID, event.Event)
	}
}
func (p *SessionProjector) ingestTrail(ctx context.Context, workspace, session string, event activitymodel.TrailEvent) {
	switch event.Kind {
	case activitymodel.TrailKindTool, activitymodel.TrailKindCommand, activitymodel.TrailKindSkill:
	default:
		return
	}
	item, e := p.service.Repo().FindSessionItem(ctx, workspace, session)
	if e != nil || item == nil {
		return
	}
	payload, _ := json.Marshal(map[string]any{"kind": event.Kind, "summary": event.Summary})
	_, _ = p.service.IngestEvent(ctx, workgraph.NewWorkEvent{WorkItemID: item.ID, WorkspaceID: workspace, Actor: workgraph.ActorAgent, EventType: "tool_call", Payload: payload})
}
func (p *SessionProjector) ReconcileSessions(caller context.Context, workspace string) {
	ctx, done, ok := p.admit(caller)
	if !ok {
		return
	}
	defer done()
	p.reconcileSessions(ctx, workspace)
}
func (p *SessionProjector) ReconcileAllSessions(caller context.Context) {
	ctx, done, ok := p.admit(caller)
	if !ok {
		return
	}
	defer done()
	p.reconcileAllSessions(ctx)
}
func (p *SessionProjector) reconcileAllSessions(ctx context.Context) {
	spaces, e := p.workspaces.ListAll(ctx)
	if e != nil {
		slog.Debug("workgraph session reconcile: list workspaces", "error", e)
		return
	}
	for _, space := range spaces {
		if ctx.Err() != nil {
			return
		}
		p.reconcileSessions(ctx, space.ID)
	}
}
func (p *SessionProjector) reconcileSessions(ctx context.Context, workspace string) {
	archived, kind := false, "agent"
	sessions, e := p.sessions.ListFiltered(ctx, []sessionsrepo.Scope{{WorkspaceID: workspace}}, sessionsrepo.ListFilter{Archived: &archived, Kind: &kind})
	if e != nil {
		slog.Debug("workgraph reconcile sessions", "error", e)
		return
	}
	type candidate struct {
		session sessionmodel.Session
		up      workgraph.WorkItemUpsert
	}
	candidates := []candidate{}
	keys := []workgraph.SourceKey{}
	for _, s := range sessions {
		if up := SessionUpsert(s); up != nil {
			candidates = append(candidates, candidate{s, *up})
			keys = append(keys, workgraph.SourceKey{Kind: up.Kind, SourceID: up.SourceID})
		}
	}
	if len(keys) == 0 {
		return
	}
	known, e := p.service.Repo().FindBySources(ctx, workspace, keys, workgraph.ArtifactSession)
	if e != nil {
		known = nil
	}
	for _, candidate := range candidates {
		if ctx.Err() != nil {
			return
		}
		up := candidate.up
		prev, exists := known[workgraph.SourceKey{Kind: up.Kind, SourceID: up.SourceID}]
		item := prev.Item
		if !exists || workgraph.UpsertChanges(prev.Item, up) {
			item, e = p.service.Record(ctx, up)
			if e != nil {
				slog.Debug("workgraph reconcile session", "error", e)
				continue
			}
		}
		if !exists || !prev.HasArtifact {
			a := sessionArtifact(item, candidate.session)
			present, _ := p.service.Repo().HasArtifact(ctx, a.WorkItemID, a.Kind, a.Reference)
			if !present {
				_, _ = p.service.AddArtifact(ctx, a)
			}
		}
	}
}
