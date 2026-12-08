package workgraph

import (
	"context"
	"encoding/json"
	"otto/internal/events"
	"otto/internal/orderedjson"
)

type Service struct {
	repo   *Repo
	events *events.Bus
}

func New(repo *Repo, bus *events.Bus) *Service { return &Service{repo, bus} }
func (s *Service) Repo() *Repo                 { return s.repo }
func (s *Service) emit(item WorkItem) {
	if s.events != nil {
		_, _ = s.events.Publish(events.WorkGraphUpdated{WorkspaceID: item.WorkspaceID, ItemID: item.ID, Kind: string(item.Kind), Status: string(item.Status)})
	}
}
func auditField(key string, value any) orderedjson.Entry {
	return orderedjson.Entry{Key: key, Value: value}
}
func jsonValue(fields ...orderedjson.Entry) json.RawMessage {
	value := orderedjson.New()
	for _, field := range fields {
		value.Set(field.Key, field.Value)
	}
	raw, err := orderedjson.Marshal(value)
	if err != nil {
		return json.RawMessage(`null`)
	}
	return raw
}
func (s *Service) Record(ctx context.Context, up WorkItemUpsert) (WorkItem, error) {
	item, _, e := s.RecordCreated(ctx, up)
	return item, e
}
func (s *Service) RecordCreated(ctx context.Context, up WorkItemUpsert) (WorkItem, bool, error) {
	result, e := s.repo.UpsertItem(ctx, up)
	if e != nil {
		return WorkItem{}, false, e
	}
	item := result.Item
	changed := result.PrevStatus != nil && *result.PrevStatus != item.Status
	if result.Created {
		_, _ = s.repo.AppendEvent(ctx, NewWorkEvent{WorkItemID: item.ID, WorkspaceID: item.WorkspaceID, Actor: up.OwnerKind, EventType: "created", Payload: jsonValue(auditField("kind", item.Kind), auditField("title", item.Title))})
	} else if changed {
		_, _ = s.repo.AppendEvent(ctx, NewWorkEvent{WorkItemID: item.ID, WorkspaceID: item.WorkspaceID, Actor: ActorSystem, EventType: "status_changed", Payload: jsonValue(auditField("from", result.PrevStatus), auditField("to", item.Status))})
	}
	if result.Created || changed {
		s.emit(item)
	}
	return item, result.Created, nil
}
func (s *Service) IngestEvent(ctx context.Context, ev NewWorkEvent) (WorkEvent, error) {
	return s.repo.AppendEvent(ctx, ev)
}
func (s *Service) SetStatusBySession(ctx context.Context, workspace, session, raw string) error {
	item, e := s.repo.FindSessionItem(ctx, workspace, session)
	if e != nil || item == nil {
		return e
	}
	next := FromSource(item.Kind, raw)
	if next == item.Status {
		return nil
	}
	if e = s.repo.SetStatus(ctx, workspace, item.ID, next); e != nil {
		return e
	}
	_, _ = s.repo.AppendEvent(ctx, NewWorkEvent{WorkItemID: item.ID, WorkspaceID: workspace, Actor: ActorSystem, EventType: "status_changed", Payload: jsonValue(auditField("from", item.Status), auditField("to", next))})
	item.Status = next
	s.emit(*item)
	return nil
}

// AddEdge deliberately has no audit/broadcast, matching source implementation
// despite its source comment. Human API mutations use AddEdgeEmit.
func (s *Service) AddEdge(ctx context.Context, workspace, from, to string, relation EdgeRelation) (WorkEdge, error) {
	return s.repo.AddEdge(ctx, workspace, from, to, relation)
}
func (s *Service) AddEdgeEmit(ctx context.Context, workspace, from, to string, relation EdgeRelation, actor WorkActor) (WorkEdge, error) {
	edge, e := s.repo.AddEdge(ctx, workspace, from, to, relation)
	if e != nil {
		return edge, e
	}
	_, _ = s.repo.AppendEvent(ctx, NewWorkEvent{WorkItemID: from, WorkspaceID: workspace, Actor: actor, EventType: "edge_added", Payload: jsonValue(auditField("to", to), auditField("relation", relation))})
	item, e := s.repo.GetItem(ctx, workspace, from)
	if e != nil {
		return WorkEdge{}, e
	}
	s.emit(item)
	return edge, nil
}
func (s *Service) AddArtifact(ctx context.Context, a NewArtifact) (WorkArtifact, error) {
	art, e := s.repo.AddArtifact(ctx, a)
	if e != nil {
		return art, e
	}
	_, _ = s.repo.AppendEvent(ctx, NewWorkEvent{WorkItemID: a.WorkItemID, WorkspaceID: a.WorkspaceID, Actor: ActorSystem, EventType: "artifact_added", Payload: jsonValue(auditField("kind", a.Kind), auditField("title", a.Title), auditField("ref", a.Reference))})
	return art, nil
}
func (s *Service) SetCost(ctx context.Context, workspace, id string, cost float64) error {
	return s.repo.SetCost(ctx, workspace, id, cost)
}
func (s *Service) RequestApproval(ctx context.Context, workspace, id string, reason *string, by string) (WorkApproval, error) {
	a, e := s.repo.RequestApproval(ctx, workspace, id, reason, by)
	if e != nil {
		return a, e
	}
	_, _ = s.repo.AppendEvent(ctx, NewWorkEvent{WorkItemID: id, WorkspaceID: workspace, Actor: ActorUser, EventType: "approval_requested", Payload: jsonValue(auditField("approval_id", a.ID), auditField("reason", reason), auditField("by", by))})
	if item, e := s.repo.GetItem(ctx, workspace, id); e == nil {
		s.emit(item)
	}
	return a, nil
}
func (s *Service) DecideApproval(ctx context.Context, workspace, id string, status ApprovalStatus, by string, note *string) (WorkApproval, error) {
	a, e := s.repo.DecideApproval(ctx, workspace, id, status, by, note)
	if e != nil {
		return a, e
	}
	_, _ = s.repo.AppendEvent(ctx, NewWorkEvent{WorkItemID: a.WorkItemID, WorkspaceID: workspace, Actor: ActorUser, EventType: "approval_decided", Payload: jsonValue(auditField("approval_id", a.ID), auditField("decision", status), auditField("by", by), auditField("note", note))})
	if item, e := s.repo.GetItem(ctx, workspace, a.WorkItemID); e == nil {
		s.emit(item)
	}
	return a, nil
}
func (s *Service) PatchItem(ctx context.Context, workspace, id string, risk *RiskLevel, goal, result *string) (WorkItem, error) {
	item, e := s.repo.PatchItem(ctx, workspace, id, risk, goal, result)
	if e != nil {
		return item, e
	}
	_, _ = s.repo.AppendEvent(ctx, NewWorkEvent{WorkItemID: id, WorkspaceID: workspace, Actor: ActorUser, EventType: "note", Payload: jsonValue(auditField("risk", risk), auditField("goal_set", goal != nil), auditField("result_set", result != nil))})
	s.emit(item)
	return item, nil
}
