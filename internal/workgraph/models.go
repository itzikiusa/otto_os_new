package workgraph

import (
	"encoding/json"
	"otto/internal/chronotime"
)

type WorkItem struct {
	ID             string           `json:"id"`
	WorkspaceID    string           `json:"workspace_id"`
	Kind           WorkKind         `json:"kind"`
	SourceID       string           `json:"source_id"`
	Title          string           `json:"title"`
	Goal           *string          `json:"goal"`
	Status         WorkStatus       `json:"status"`
	Owner          *string          `json:"owner"`
	OwnerKind      WorkActor        `json:"owner_kind"`
	RepoID         *string          `json:"repo_id"`
	Branch         *string          `json:"branch"`
	CostSoFar      float64          `json:"cost_so_far"`
	RiskLevel      RiskLevel        `json:"risk_level"`
	ResultSummary  *string          `json:"result_summary"`
	ContextSummary *string          `json:"context_summary"`
	StartedByID    *string          `json:"started_by_id"`
	LastEventAt    *chronotime.Time `json:"last_event_at"`
	CreatedAt      chronotime.Time  `json:"created_at"`
	UpdatedAt      chronotime.Time  `json:"updated_at"`
}
type WorkEdge struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	FromItemID  string          `json:"from_item_id"`
	ToItemID    string          `json:"to_item_id"`
	Relation    EdgeRelation    `json:"relation"`
	CreatedAt   chronotime.Time `json:"created_at"`
}
type EdgeView struct {
	Relation   EdgeRelation `json:"relation"`
	Direction  string       `json:"direction"`
	PeerID     string       `json:"peer_id"`
	PeerKind   WorkKind     `json:"peer_kind"`
	PeerTitle  string       `json:"peer_title"`
	PeerStatus WorkStatus   `json:"peer_status"`
}
type WorkEvent struct {
	ID          string          `json:"id"`
	WorkItemID  string          `json:"work_item_id"`
	WorkspaceID string          `json:"workspace_id"`
	TS          chronotime.Time `json:"ts"`
	Actor       WorkActor       `json:"actor"`
	EventType   string          `json:"event_type"`
	Payload     json.RawMessage `json:"payload"`
	CreatedAt   chronotime.Time `json:"created_at"`
}
type WorkArtifact struct {
	ID          string          `json:"id"`
	WorkItemID  string          `json:"work_item_id"`
	WorkspaceID string          `json:"workspace_id"`
	Kind        ArtifactKind    `json:"kind"`
	Title       string          `json:"title"`
	Reference   *string         `json:"ref"`
	Payload     json.RawMessage `json:"payload"`
	CreatedAt   chronotime.Time `json:"created_at"`
}
type WorkApproval struct {
	ID           string           `json:"id"`
	WorkItemID   string           `json:"work_item_id"`
	WorkspaceID  string           `json:"workspace_id"`
	Status       ApprovalStatus   `json:"status"`
	Reason       *string          `json:"reason"`
	RequestedBy  string           `json:"requested_by"`
	RequestedAt  chronotime.Time  `json:"requested_at"`
	DecidedBy    *string          `json:"decided_by"`
	DecidedAt    *chronotime.Time `json:"decided_at"`
	DecisionNote *string          `json:"decision_note"`
}
type WorkItemUpsert struct {
	WorkspaceID    string     `json:"workspace_id"`
	Kind           WorkKind   `json:"kind"`
	SourceID       string     `json:"source_id"`
	Title          string     `json:"title"`
	Goal           *string    `json:"goal"`
	Status         WorkStatus `json:"status"`
	Owner          *string    `json:"owner"`
	OwnerKind      WorkActor  `json:"owner_kind"`
	RepoID         *string    `json:"repo_id"`
	Branch         *string    `json:"branch"`
	CostSoFar      *float64   `json:"cost_so_far"`
	RiskLevel      RiskLevel  `json:"risk_level"`
	ResultSummary  *string    `json:"result_summary"`
	ContextSummary *string    `json:"context_summary"`
	StartedByID    *string    `json:"started_by_id"`
}
type UpsertResult struct {
	Item       WorkItem    `json:"item"`
	Created    bool        `json:"created"`
	PrevStatus *WorkStatus `json:"prev_status"`
}
type NewWorkEvent struct {
	WorkItemID  string          `json:"work_item_id"`
	WorkspaceID string          `json:"workspace_id"`
	Actor       WorkActor       `json:"actor"`
	EventType   string          `json:"event_type"`
	Payload     json.RawMessage `json:"payload"`
}
type NewArtifact struct {
	WorkItemID  string          `json:"work_item_id"`
	WorkspaceID string          `json:"workspace_id"`
	Kind        ArtifactKind    `json:"kind"`
	Title       string          `json:"title"`
	Reference   *string         `json:"reference"`
	Payload     json.RawMessage `json:"payload"`
}
type MissionFilter struct {
	Kind   *WorkKind   `json:"kind"`
	Status *WorkStatus `json:"status"`
	Risk   *RiskLevel  `json:"risk"`
	Q      *string     `json:"q"`
	Limit  *int64      `json:"limit"`
}
type WorkItemDetail struct {
	WorkItem
	Edges            []EdgeView     `json:"edges"`
	Events           []WorkEvent    `json:"events"`
	Artifacts        []WorkArtifact `json:"artifacts"`
	Approvals        []WorkApproval `json:"approvals"`
	PendingApprovals int64          `json:"pending_approvals"`
	NeedsApproval    bool           `json:"needs_approval"`
}
type CountBucket struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}
type MissionSummary struct {
	Total         int64         `json:"total"`
	Active        int64         `json:"active"`
	NeedsApproval int64         `json:"needs_approval"`
	TotalCost     float64       `json:"total_cost"`
	ByKind        []CountBucket `json:"by_kind"`
	ByStatus      []CountBucket `json:"by_status"`
	ByRisk        []CountBucket `json:"by_risk"`
}
type GraphNode struct {
	ID            string     `json:"id"`
	Kind          WorkKind   `json:"kind"`
	Title         string     `json:"title"`
	Status        WorkStatus `json:"status"`
	RiskLevel     RiskLevel  `json:"risk_level"`
	CostSoFar     float64    `json:"cost_so_far"`
	OwnerKind     WorkActor  `json:"owner_kind"`
	NeedsApproval bool       `json:"needs_approval"`
}
type GraphEdge struct {
	FromItemID string       `json:"from_item_id"`
	ToItemID   string       `json:"to_item_id"`
	Relation   EdgeRelation `json:"relation"`
}
type GraphView struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}
type SourceKey struct {
	Kind     WorkKind
	SourceID string
}
type SourceFound struct {
	Item        WorkItem
	HasArtifact bool
}
type ArtifactKey struct {
	Kind         string
	Reference    string
	HasReference bool
}

func ArtifactKeyFor(kind ArtifactKind, ref *string) ArtifactKey {
	k := ArtifactKey{Kind: string(kind)}
	if ref != nil {
		k.Reference = *ref
		k.HasReference = true
	}
	return k
}
