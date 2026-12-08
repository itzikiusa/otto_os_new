package workgraph

import (
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
)

type scanner interface{ Scan(...any) error }

func internal(s string) error { return core.Error{Kind: core.Internal, Detail: s} }
func timestamp(raw string) (chronotime.Time, error) {
	v, e := chronotime.ParseRFC3339(raw)
	if e != nil {
		return v, internal(fmt.Sprintf("bad timestamp '%s': %v", raw, e))
	}
	return v, nil
}
func validJSON(raw json.RawMessage) (json.RawMessage, error) {
	v, e := materializeValue(raw)
	if e != nil {
		return nil, internal("bad json column: " + e.Error())
	}
	return v, nil
}
func scanItem(row scanner) (WorkItem, error) {
	var v WorkItem
	var rawLastEventAt *string
	var rawCreatedAt string
	var rawUpdatedAt string
	if e := row.Scan(&v.ID, &v.WorkspaceID, &v.Kind, &v.SourceID, &v.Title, &v.Goal, &v.Status, &v.Owner, &v.OwnerKind, &v.RepoID, &v.Branch, &v.CostSoFar, &v.RiskLevel, &v.ResultSummary, &v.ContextSummary, &v.StartedByID, &rawLastEventAt, &rawCreatedAt, &rawUpdatedAt); e != nil {
		return v, e
	}
	if _, ok := ParseWorkKind(string(v.Kind)); !ok {
		return v, internal(fmt.Sprintf("bad kind value '%s'", v.Kind))
	}
	if _, ok := ParseWorkStatus(string(v.Status)); !ok {
		return v, internal(fmt.Sprintf("bad status value '%s'", v.Status))
	}
	if _, ok := ParseWorkActor(string(v.OwnerKind)); !ok {
		return v, internal(fmt.Sprintf("bad owner_kind value '%s'", v.OwnerKind))
	}
	if _, ok := ParseRiskLevel(string(v.RiskLevel)); !ok {
		return v, internal(fmt.Sprintf("bad risk_level value '%s'", v.RiskLevel))
	}
	if rawLastEventAt != nil {
		parsed, e := timestamp(*rawLastEventAt)
		if e != nil {
			return v, e
		}
		v.LastEventAt = &parsed
	}
	parsedCreatedAt, e := timestamp(rawCreatedAt)
	if e != nil {
		return v, e
	}
	v.CreatedAt = parsedCreatedAt
	parsedUpdatedAt, e := timestamp(rawUpdatedAt)
	if e != nil {
		return v, e
	}
	v.UpdatedAt = parsedUpdatedAt
	return v, nil
}
func scanEdge(row scanner) (WorkEdge, error) {
	var v WorkEdge
	var rawCreatedAt string
	if e := row.Scan(&v.ID, &v.WorkspaceID, &v.FromItemID, &v.ToItemID, &v.Relation, &rawCreatedAt); e != nil {
		return v, e
	}
	if _, ok := ParseEdgeRelation(string(v.Relation)); !ok {
		return v, internal(fmt.Sprintf("bad relation value '%s'", v.Relation))
	}
	parsedCreatedAt, e := timestamp(rawCreatedAt)
	if e != nil {
		return v, e
	}
	v.CreatedAt = parsedCreatedAt
	return v, nil
}
func scanEdgeView(row scanner) (EdgeView, error) {
	var v EdgeView
	if e := row.Scan(&v.Relation, &v.Direction, &v.PeerID, &v.PeerKind, &v.PeerTitle, &v.PeerStatus); e != nil {
		return v, e
	}
	if _, ok := ParseEdgeRelation(string(v.Relation)); !ok {
		return v, internal(fmt.Sprintf("bad relation value '%s'", v.Relation))
	}
	if _, ok := ParseWorkKind(string(v.PeerKind)); !ok {
		return v, internal(fmt.Sprintf("bad kind value '%s'", v.PeerKind))
	}
	if _, ok := ParseWorkStatus(string(v.PeerStatus)); !ok {
		return v, internal(fmt.Sprintf("bad status value '%s'", v.PeerStatus))
	}
	return v, nil
}
func scanEvent(row scanner) (WorkEvent, error) {
	var v WorkEvent
	var rawPayload string
	var rawTS string
	var rawCreatedAt string
	if e := row.Scan(&v.ID, &v.WorkItemID, &v.WorkspaceID, &rawTS, &v.Actor, &v.EventType, &rawPayload, &rawCreatedAt); e != nil {
		return v, e
	}
	parsedTS, e := timestamp(rawTS)
	if e != nil {
		return v, e
	}
	v.TS = parsedTS
	if _, ok := ParseWorkActor(string(v.Actor)); !ok {
		return v, internal(fmt.Sprintf("bad actor value '%s'", v.Actor))
	}
	parsedPayload, e := validJSON(json.RawMessage(rawPayload))
	if e != nil {
		return v, e
	}
	v.Payload = parsedPayload
	parsedCreatedAt, e := timestamp(rawCreatedAt)
	if e != nil {
		return v, e
	}
	v.CreatedAt = parsedCreatedAt
	return v, nil
}
func scanArtifact(row scanner) (WorkArtifact, error) {
	var v WorkArtifact
	var rawPayload string
	var rawCreatedAt string
	if e := row.Scan(&v.ID, &v.WorkItemID, &v.WorkspaceID, &v.Kind, &v.Title, &v.Reference, &rawPayload, &rawCreatedAt); e != nil {
		return v, e
	}
	if _, ok := ParseArtifactKind(string(v.Kind)); !ok {
		return v, internal(fmt.Sprintf("bad artifact kind value '%s'", v.Kind))
	}
	parsedPayload, e := validJSON(json.RawMessage(rawPayload))
	if e != nil {
		return v, e
	}
	v.Payload = parsedPayload
	parsedCreatedAt, e := timestamp(rawCreatedAt)
	if e != nil {
		return v, e
	}
	v.CreatedAt = parsedCreatedAt
	return v, nil
}
func scanApproval(row scanner) (WorkApproval, error) {
	var v WorkApproval
	var rawRequestedAt string
	var rawDecidedAt *string
	if e := row.Scan(&v.ID, &v.WorkItemID, &v.WorkspaceID, &v.Status, &v.Reason, &v.RequestedBy, &rawRequestedAt, &v.DecidedBy, &rawDecidedAt, &v.DecisionNote); e != nil {
		return v, e
	}
	if _, ok := ParseApprovalStatus(string(v.Status)); !ok {
		return v, internal(fmt.Sprintf("bad approval status value '%s'", v.Status))
	}
	parsedRequestedAt, e := timestamp(rawRequestedAt)
	if e != nil {
		return v, e
	}
	v.RequestedAt = parsedRequestedAt
	if rawDecidedAt != nil {
		parsed, e := timestamp(*rawDecidedAt)
		if e != nil {
			return v, e
		}
		v.DecidedAt = &parsed
	}
	return v, nil
}
