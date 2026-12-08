// Package proof ports the source evidence domain and shared real SQLite service.
package proof

import (
	"encoding/json"
	"fmt"
)

const (
	StoreCap               = 2 * 1024 * 1024
	PreviewCap             = 8 * 1024
	MediaCap               = 25 * 1024 * 1024
	SnapshotArtifactCap    = 64 * 1024
	RiskyThreshold         = 50
	DoneReadyThreshold     = 80
	PRConsistencyThreshold = 70
)

type ProofStatus string

const (
	StatusMissing ProofStatus = "missing"
	StatusPartial ProofStatus = "partial"
	StatusPassed  ProofStatus = "passed"
	StatusFailed  ProofStatus = "failed"
	StatusWaived  ProofStatus = "waived"
)

func (v ProofStatus) Valid() bool {
	switch v {
	case StatusMissing, StatusPartial, StatusPassed, StatusFailed, StatusWaived:
		return true
	}
	return false
}
func (v *ProofStatus) UnmarshalJSON(raw []byte) error {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	x := ProofStatus(s)
	if !x.Valid() {
		return fmt.Errorf("unknown ProofStatus %q", s)
	}
	*v = x
	return nil
}

type ArtifactKind string

const (
	ArtifactCommand    ArtifactKind = "command"
	ArtifactLog        ArtifactKind = "log"
	ArtifactScreenshot ArtifactKind = "screenshot"
	ArtifactVideo      ArtifactKind = "video"
	ArtifactDiff       ArtifactKind = "diff"
	ArtifactCi         ArtifactKind = "ci"
	ArtifactApi        ArtifactKind = "api"
	ArtifactDb         ArtifactKind = "db"
	ArtifactKafka      ArtifactKind = "kafka"
	ArtifactReview     ArtifactKind = "review"
	ArtifactApproval   ArtifactKind = "approval"
	ArtifactPrCheck    ArtifactKind = "pr_check"
	ArtifactSelfReview ArtifactKind = "self_review"
)

func (v ArtifactKind) Valid() bool {
	switch v {
	case ArtifactCommand, ArtifactLog, ArtifactScreenshot, ArtifactVideo, ArtifactDiff, ArtifactCi, ArtifactApi, ArtifactDb, ArtifactKafka, ArtifactReview, ArtifactApproval, ArtifactPrCheck, ArtifactSelfReview:
		return true
	}
	return false
}
func (v *ArtifactKind) UnmarshalJSON(raw []byte) error {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	x := ArtifactKind(s)
	if !x.Valid() {
		return fmt.Errorf("unknown ProofArtifactKind %q", s)
	}
	*v = x
	return nil
}

type ArtifactStatus string

const (
	ArtifactPassed  ArtifactStatus = "passed"
	ArtifactFailed  ArtifactStatus = "failed"
	ArtifactPending ArtifactStatus = "pending"
	ArtifactInfo    ArtifactStatus = "info"
)

func (v ArtifactStatus) Valid() bool {
	switch v {
	case ArtifactPassed, ArtifactFailed, ArtifactPending, ArtifactInfo:
		return true
	}
	return false
}
func (v *ArtifactStatus) UnmarshalJSON(raw []byte) error {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	x := ArtifactStatus(s)
	if !x.Valid() {
		return fmt.Errorf("unknown ProofArtifactStatus %q", s)
	}
	*v = x
	return nil
}

type WorkItemKind string

const (
	WorkItemSession     WorkItemKind = "session"
	WorkItemGoalLoop    WorkItemKind = "goal_loop"
	WorkItemReview      WorkItemKind = "review"
	WorkItemWorkflowRun WorkItemKind = "workflow_run"
	WorkItemTask        WorkItemKind = "task"
	WorkItemManual      WorkItemKind = "manual"
)

func (v WorkItemKind) Valid() bool {
	switch v {
	case WorkItemSession, WorkItemGoalLoop, WorkItemReview, WorkItemWorkflowRun, WorkItemTask, WorkItemManual:
		return true
	}
	return false
}
func (v *WorkItemKind) UnmarshalJSON(raw []byte) error {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	x := WorkItemKind(s)
	if !x.Valid() {
		return fmt.Errorf("unknown WorkItemKind %q", s)
	}
	*v = x
	return nil
}

type Badge string

const (
	BadgeNoProof          Badge = "no_proof"
	BadgeTestsPassed      Badge = "tests_passed"
	BadgeTestsFailed      Badge = "tests_failed"
	BadgeHumanApproved    Badge = "human_approved"
	BadgeRiskyChange      Badge = "risky_change"
	BadgeCiMissing        Badge = "ci_missing"
	BadgeCiPassed         Badge = "ci_passed"
	BadgeCiFailed         Badge = "ci_failed"
	BadgeCiPending        Badge = "ci_pending"
	BadgeDbApiVerified    Badge = "db_api_verified"
	BadgeUiVerified       Badge = "ui_verified"
	BadgePrInconsistent   Badge = "pr_inconsistent"
	BadgeReviewUnresolved Badge = "review_unresolved"
	BadgeWaived           Badge = "waived"
)

func (v Badge) Valid() bool {
	switch v {
	case BadgeNoProof, BadgeTestsPassed, BadgeTestsFailed, BadgeHumanApproved, BadgeRiskyChange, BadgeCiMissing, BadgeCiPassed, BadgeCiFailed, BadgeCiPending, BadgeDbApiVerified, BadgeUiVerified, BadgePrInconsistent, BadgeReviewUnresolved, BadgeWaived:
		return true
	}
	return false
}
func (v *Badge) UnmarshalJSON(raw []byte) error {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	x := Badge(s)
	if !x.Valid() {
		return fmt.Errorf("unknown ProofBadge %q", s)
	}
	*v = x
	return nil
}

func (k ArtifactKind) IsMedia() bool { return k == ArtifactScreenshot || k == ArtifactVideo }

type Pack struct {
	ID           string       `json:"id"`
	WorkspaceID  string       `json:"workspace_id"`
	WorkItemKind WorkItemKind `json:"work_item_kind"`
	WorkItemID   string       `json:"work_item_id"`
	Title        string       `json:"title"`
	Status       ProofStatus  `json:"status"`
	Summary      string       `json:"summary"`
	RiskScore    uint8        `json:"risk_score"`
	DoneScore    uint8        `json:"done_score"`
	ParentPackID *string      `json:"parent_pack_id"`
	RepoID       *string      `json:"repo_id"`
	PRNumber     *int64       `json:"pr_number"`
	WaivedBy     *string      `json:"waived_by"`
	WaivedReason *string      `json:"waived_reason"`
	WaivedAt     *string      `json:"waived_at"`
	ArchivedAt   *string      `json:"archived_at"`
	CreatedBy    string       `json:"created_by"`
	CreatedAt    string       `json:"created_at"`
	UpdatedAt    string       `json:"updated_at"`
}
type Artifact struct {
	ID            string         `json:"id"`
	ProofPackID   string         `json:"proof_pack_id"`
	WorkspaceID   string         `json:"workspace_id"`
	Kind          ArtifactKind   `json:"kind"`
	Title         string         `json:"title"`
	ContentRef    *string        `json:"content_ref"`
	Status        ArtifactStatus `json:"status"`
	Metadata      any            `json:"metadata"`
	ContentSHA256 *string        `json:"content_sha256"`
	CreatedBy     string         `json:"created_by"`
	CreatedAt     string         `json:"created_at"`
	UpdatedAt     string         `json:"updated_at"`
}
type RepoProofConfig struct {
	RequireTest          bool    `json:"require_test"`
	TestCmd              *string `json:"test_cmd"`
	RequireCI            bool    `json:"require_ci"`
	RequirePRConsistency bool    `json:"require_pr_consistency"`
	RequireReview        bool    `json:"require_review"`
}
type DoneContractPolicy struct{ RequireTest, RequireCI, RequirePRConsistency, RequireReview bool }

func (p DoneContractPolicy) WithRepo(c RepoProofConfig) DoneContractPolicy {
	return DoneContractPolicy{p.RequireTest || c.RequireTest, p.RequireCI || c.RequireCI, p.RequirePRConsistency || c.RequirePRConsistency, p.RequireReview || c.RequireReview}
}

type ContractItem struct {
	Key       string `json:"key"`
	Label     string `json:"label"`
	Required  bool   `json:"required"`
	Satisfied bool   `json:"satisfied"`
	Weight    uint8  `json:"weight"`
	Detail    string `json:"detail"`
}
type DoneContract struct {
	Score     uint8          `json:"score"`
	Satisfied uint32         `json:"satisfied"`
	Required  uint32         `json:"required"`
	Items     []ContractItem `json:"items"`
}

// Initialism aliases retain idiomatic host call sites and exact source wire.
const (
	ArtifactCI      = ArtifactCi
	ArtifactAPI     = ArtifactApi
	ArtifactDB      = ArtifactDb
	ArtifactPRCheck = ArtifactPrCheck
)
