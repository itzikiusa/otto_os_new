package workgraph

import (
	"encoding/json"
	"fmt"
	"strings"
)

type WorkKind string

const (
	KindSession         WorkKind = "session"
	KindSwarm           WorkKind = "swarm"
	KindGoalLoop        WorkKind = "goal_loop"
	KindWorkflow        WorkKind = "workflow"
	KindReview          WorkKind = "review"
	KindProductStory    WorkKind = "product_story"
	KindPR              WorkKind = "pr"
	KindExternalTrigger WorkKind = "external_trigger"
	KindOttoRun         WorkKind = "otto_run"
)

func ParseWorkKind(s string) (WorkKind, bool) {
	switch s {
	case "session":
		return KindSession, true
	case "swarm":
		return KindSwarm, true
	case "goal_loop":
		return KindGoalLoop, true
	case "workflow":
		return KindWorkflow, true
	case "review":
		return KindReview, true
	case "product_story":
		return KindProductStory, true
	case "pr":
		return KindPR, true
	case "external_trigger":
		return KindExternalTrigger, true
	case "otto_run":
		return KindOttoRun, true
	}
	return "", false
}
func (v WorkKind) String() string { return string(v) }
func (v WorkKind) MarshalJSON() ([]byte, error) {
	if _, ok := ParseWorkKind(string(v)); !ok {
		return nil, fmt.Errorf("invalid WorkKind %q", v)
	}
	return json.Marshal(string(v))
}
func (v *WorkKind) UnmarshalJSON(b []byte) error {
	var raw string
	if e := json.Unmarshal(b, &raw); e != nil {
		return e
	}
	parsed, ok := ParseWorkKind(raw)
	if !ok {
		return fmt.Errorf("unknown variant %q", raw)
	}
	*v = parsed
	return nil
}

type WorkStatus string

const (
	StatusPending   WorkStatus = "pending"
	StatusRunning   WorkStatus = "running"
	StatusWaiting   WorkStatus = "waiting"
	StatusBlocked   WorkStatus = "blocked"
	StatusSucceeded WorkStatus = "succeeded"
	StatusFailed    WorkStatus = "failed"
	StatusCancelled WorkStatus = "cancelled"
	StatusDone      WorkStatus = "done"
)

func ParseWorkStatus(s string) (WorkStatus, bool) {
	switch s {
	case "pending":
		return StatusPending, true
	case "running":
		return StatusRunning, true
	case "waiting":
		return StatusWaiting, true
	case "blocked":
		return StatusBlocked, true
	case "succeeded":
		return StatusSucceeded, true
	case "failed":
		return StatusFailed, true
	case "cancelled":
		return StatusCancelled, true
	case "done":
		return StatusDone, true
	}
	return "", false
}
func (v WorkStatus) String() string { return string(v) }
func (v WorkStatus) MarshalJSON() ([]byte, error) {
	if _, ok := ParseWorkStatus(string(v)); !ok {
		return nil, fmt.Errorf("invalid WorkStatus %q", v)
	}
	return json.Marshal(string(v))
}
func (v *WorkStatus) UnmarshalJSON(b []byte) error {
	var raw string
	if e := json.Unmarshal(b, &raw); e != nil {
		return e
	}
	parsed, ok := ParseWorkStatus(raw)
	if !ok {
		return fmt.Errorf("unknown variant %q", raw)
	}
	*v = parsed
	return nil
}

type EdgeRelation string

const (
	RelationSpawned   EdgeRelation = "spawned"
	RelationDependsOn EdgeRelation = "depends_on"
	RelationFixes     EdgeRelation = "fixes"
	RelationReviews   EdgeRelation = "reviews"
	RelationVerifies  EdgeRelation = "verifies"
	RelationBlocks    EdgeRelation = "blocks"
	RelationBelongsTo EdgeRelation = "belongs_to"
)

func ParseEdgeRelation(s string) (EdgeRelation, bool) {
	switch s {
	case "spawned":
		return RelationSpawned, true
	case "depends_on":
		return RelationDependsOn, true
	case "fixes":
		return RelationFixes, true
	case "reviews":
		return RelationReviews, true
	case "verifies":
		return RelationVerifies, true
	case "blocks":
		return RelationBlocks, true
	case "belongs_to":
		return RelationBelongsTo, true
	}
	return "", false
}
func (v EdgeRelation) String() string { return string(v) }
func (v EdgeRelation) MarshalJSON() ([]byte, error) {
	if _, ok := ParseEdgeRelation(string(v)); !ok {
		return nil, fmt.Errorf("invalid EdgeRelation %q", v)
	}
	return json.Marshal(string(v))
}
func (v *EdgeRelation) UnmarshalJSON(b []byte) error {
	var raw string
	if e := json.Unmarshal(b, &raw); e != nil {
		return e
	}
	parsed, ok := ParseEdgeRelation(raw)
	if !ok {
		return fmt.Errorf("unknown variant %q", raw)
	}
	*v = parsed
	return nil
}

type WorkActor string

const (
	ActorUser        WorkActor = "user"
	ActorAgent       WorkActor = "agent"
	ActorSystem      WorkActor = "system"
	ActorIntegration WorkActor = "integration"
)

func ParseWorkActor(s string) (WorkActor, bool) {
	switch s {
	case "user":
		return ActorUser, true
	case "agent":
		return ActorAgent, true
	case "system":
		return ActorSystem, true
	case "integration":
		return ActorIntegration, true
	}
	return "", false
}
func (v WorkActor) String() string { return string(v) }
func (v WorkActor) MarshalJSON() ([]byte, error) {
	if _, ok := ParseWorkActor(string(v)); !ok {
		return nil, fmt.Errorf("invalid WorkActor %q", v)
	}
	return json.Marshal(string(v))
}
func (v *WorkActor) UnmarshalJSON(b []byte) error {
	var raw string
	if e := json.Unmarshal(b, &raw); e != nil {
		return e
	}
	parsed, ok := ParseWorkActor(raw)
	if !ok {
		return fmt.Errorf("unknown variant %q", raw)
	}
	*v = parsed
	return nil
}

type RiskLevel string

const (
	RiskLow      RiskLevel = "low"
	RiskMedium   RiskLevel = "medium"
	RiskHigh     RiskLevel = "high"
	RiskCritical RiskLevel = "critical"
)

func ParseRiskLevel(s string) (RiskLevel, bool) {
	switch s {
	case "low":
		return RiskLow, true
	case "medium":
		return RiskMedium, true
	case "high":
		return RiskHigh, true
	case "critical":
		return RiskCritical, true
	}
	return "", false
}
func (v RiskLevel) String() string { return string(v) }
func (v RiskLevel) MarshalJSON() ([]byte, error) {
	if _, ok := ParseRiskLevel(string(v)); !ok {
		return nil, fmt.Errorf("invalid RiskLevel %q", v)
	}
	return json.Marshal(string(v))
}
func (v *RiskLevel) UnmarshalJSON(b []byte) error {
	var raw string
	if e := json.Unmarshal(b, &raw); e != nil {
		return e
	}
	parsed, ok := ParseRiskLevel(raw)
	if !ok {
		return fmt.Errorf("unknown variant %q", raw)
	}
	*v = parsed
	return nil
}

type ArtifactKind string

const (
	ArtifactDiff    ArtifactKind = "diff"
	ArtifactCommit  ArtifactKind = "commit"
	ArtifactPR      ArtifactKind = "pr"
	ArtifactTestRun ArtifactKind = "test_run"
	ArtifactReport  ArtifactKind = "report"
	ArtifactFile    ArtifactKind = "file"
	ArtifactLink    ArtifactKind = "link"
	ArtifactFinding ArtifactKind = "finding"
	ArtifactSession ArtifactKind = "session"
)

func ParseArtifactKind(s string) (ArtifactKind, bool) {
	switch s {
	case "diff":
		return ArtifactDiff, true
	case "commit":
		return ArtifactCommit, true
	case "pr":
		return ArtifactPR, true
	case "test_run":
		return ArtifactTestRun, true
	case "report":
		return ArtifactReport, true
	case "file":
		return ArtifactFile, true
	case "link":
		return ArtifactLink, true
	case "finding":
		return ArtifactFinding, true
	case "session":
		return ArtifactSession, true
	}
	return "", false
}
func (v ArtifactKind) String() string { return string(v) }
func (v ArtifactKind) MarshalJSON() ([]byte, error) {
	if _, ok := ParseArtifactKind(string(v)); !ok {
		return nil, fmt.Errorf("invalid ArtifactKind %q", v)
	}
	return json.Marshal(string(v))
}
func (v *ArtifactKind) UnmarshalJSON(b []byte) error {
	var raw string
	if e := json.Unmarshal(b, &raw); e != nil {
		return e
	}
	parsed, ok := ParseArtifactKind(raw)
	if !ok {
		return fmt.Errorf("unknown variant %q", raw)
	}
	*v = parsed
	return nil
}

type ApprovalStatus string

const (
	ApprovalPending  ApprovalStatus = "pending"
	ApprovalApproved ApprovalStatus = "approved"
	ApprovalRejected ApprovalStatus = "rejected"
)

func ParseApprovalStatus(s string) (ApprovalStatus, bool) {
	switch s {
	case "pending":
		return ApprovalPending, true
	case "approved":
		return ApprovalApproved, true
	case "rejected":
		return ApprovalRejected, true
	}
	return "", false
}
func (v ApprovalStatus) String() string { return string(v) }
func (v ApprovalStatus) MarshalJSON() ([]byte, error) {
	if _, ok := ParseApprovalStatus(string(v)); !ok {
		return nil, fmt.Errorf("invalid ApprovalStatus %q", v)
	}
	return json.Marshal(string(v))
}
func (v *ApprovalStatus) UnmarshalJSON(b []byte) error {
	var raw string
	if e := json.Unmarshal(b, &raw); e != nil {
		return e
	}
	parsed, ok := ParseApprovalStatus(raw)
	if !ok {
		return fmt.Errorf("unknown variant %q", raw)
	}
	*v = parsed
	return nil
}
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func LikeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
