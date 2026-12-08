// Package findingmodel owns the shared source finding workflow DTOs.
package findingmodel

import (
	"encoding/json"
	"fmt"
	"otto/internal/orderedjson"
	"strings"
)

type FindingStatus string

const (
	StatusOpen          FindingStatus = "open"
	StatusAccepted      FindingStatus = "accepted"
	StatusFalsePositive FindingStatus = "false_positive"
	StatusFixed         FindingStatus = "fixed"
	StatusVerified      FindingStatus = "verified"
	StatusWaived        FindingStatus = "waived"
)

func ParseStatus(s string) (FindingStatus, bool) {
	v := FindingStatus(s)
	switch v {
	case StatusOpen, StatusAccepted, StatusFalsePositive, StatusFixed, StatusVerified, StatusWaived:
		return v, true
	}
	return "", false
}
func (s FindingStatus) CanTransition(to FindingStatus) bool {
	switch s {
	case StatusOpen:
		return to == StatusAccepted || to == StatusFalsePositive || to == StatusWaived
	case StatusAccepted:
		return to == StatusFixed || to == StatusVerified || to == StatusFalsePositive || to == StatusWaived || to == StatusOpen
	case StatusFixed:
		return to == StatusVerified || to == StatusFalsePositive || to == StatusWaived || to == StatusOpen
	case StatusVerified:
		return to == StatusVerified || to == StatusFalsePositive || to == StatusOpen
	case StatusFalsePositive, StatusWaived:
		return to == StatusOpen
	}
	return false
}
func (s *FindingStatus) UnmarshalJSON(b []byte) error {
	var text string
	if err := json.Unmarshal(b, &text); err != nil {
		return err
	}
	v, ok := ParseStatus(text)
	if !ok {
		return fmt.Errorf("unknown finding status %q", text)
	}
	*s = v
	return nil
}

type FindingSeverity string

func (s *FindingSeverity) UnmarshalJSON(b []byte) error {
	var text string
	if err := json.Unmarshal(b, &text); err != nil {
		return err
	}
	switch FindingSeverity(text) {
	case SeverityCritical, SeverityHigh, SeverityMedium, SeverityLow, SeverityInfo:
		*s = FindingSeverity(text)
		return nil
	}
	return fmt.Errorf("unknown finding severity %q", text)
}

const (
	SeverityCritical FindingSeverity = "critical"
	SeverityHigh     FindingSeverity = "high"
	SeverityMedium   FindingSeverity = "medium"
	SeverityLow      FindingSeverity = "low"
	SeverityInfo     FindingSeverity = "info"
)

func NormalizeSeverity(s string) FindingSeverity {
	s = strings.TrimSpace(s)
	s = strings.Map(func(r rune) rune {
		if r >= 65 && r <= 90 {
			return r + 32
		}
		return r
	}, s)
	switch s {
	case "critical", "blocker":
		return SeverityCritical
	case "bug", "high", "error", "major":
		return SeverityHigh
	case "warn", "warning", "medium":
		return SeverityMedium
	case "minor", "low":
		return SeverityLow
	}
	return SeverityInfo
}
func NormalizeLineRange(line, end *uint32) (*uint32, *uint32) {
	if line == nil {
		return nil, nil
	}
	if end != nil && *end > *line {
		return line, end
	}
	return line, nil
}

type Finding struct {
	ID                    string          `json:"id"`
	ReviewID              string          `json:"review_id"`
	WorkspaceID           string          `json:"workspace_id"`
	RepoID                string          `json:"repo_id"`
	PRNumber              *uint64         `json:"pr_number"`
	Fingerprint           string          `json:"fingerprint"`
	Severity              FindingSeverity `json:"severity"`
	Category              *string         `json:"category"`
	Path                  *string         `json:"path"`
	Line                  *uint32         `json:"line"`
	LineEnd               *uint32         `json:"line_end"`
	Title                 string          `json:"title"`
	Body                  string          `json:"body"`
	Evidence              string          `json:"evidence"`
	AgentReasoningSummary string          `json:"agent_reasoning_summary"`
	SuggestedFix          *string         `json:"suggested_fix"`
	Status                FindingStatus   `json:"status"`
	LinkedCommit          *string         `json:"linked_commit"`
	LinkedTest            *string         `json:"linked_test"`
	Reviewer              string          `json:"reviewer"`
	State                 string          `json:"state"`
	Regressed             bool            `json:"regressed"`
	RequiresHumanApproval bool            `json:"requires_human_approval"`
	ApprovalDecision      *string         `json:"approval_decision"`
	ApprovedBy            *string         `json:"approved_by"`
	ApprovedAt            *string         `json:"approved_at"`
	JiraKey               *string         `json:"jira_key"`
	JiraURL               *string         `json:"jira_url"`
	ProducedByAgent       *string         `json:"produced_by_agent"`
	RepoRuleID            *string         `json:"repo_rule_id"`
	FixSessionID          *string         `json:"fix_session_id"`
	OccurrenceCount       int64           `json:"occurrence_count"`
	CreatedAt             string          `json:"created_at"`
	UpdatedAt             string          `json:"updated_at"`
}
type FindingEvent struct {
	ID         string          `json:"id"`
	FindingID  string          `json:"finding_id"`
	Kind       string          `json:"kind"`
	Actor      string          `json:"actor"`
	FromStatus *string         `json:"from_status"`
	ToStatus   *string         `json:"to_status"`
	Detail     json.RawMessage `json:"detail"`
	CreatedAt  string          `json:"created_at"`
}
type FindingDetail struct {
	Finding Finding        `json:"finding"`
	Events  []FindingEvent `json:"events"`
}
type FindingActionResp struct {
	Finding   Finding `json:"finding"`
	SessionID *string `json:"session_id,omitempty"`
	Note      *string `json:"note,omitempty"`
}
type RepoRule struct {
	ID              string  `json:"id"`
	WorkspaceID     string  `json:"workspace_id"`
	Title           string  `json:"title"`
	Body            string  `json:"body"`
	Category        *string `json:"category"`
	Severity        *string `json:"severity"`
	Glob            *string `json:"glob"`
	SourceFindingID *string `json:"source_finding_id"`
	Enabled         bool    `json:"enabled"`
	CreatedBy       string  `json:"created_by"`
	CreatedAt       string  `json:"created_at"`
	UpdatedAt       string  `json:"updated_at"`
}
type ReviewProofPackSummary struct {
	Total      uint64            `json:"total"`
	ByStatus   map[string]uint64 `json:"by_status"`
	BySeverity map[string]uint64 `json:"by_severity"`
	Verified   uint64            `json:"verified"`
	Fixed      uint64            `json:"fixed"`
	Open       uint64            `json:"open"`
	WithCommit uint64            `json:"with_commit"`
	WithTest   uint64            `json:"with_test"`
}
type ReviewProofPackEntry struct {
	Finding Finding        `json:"finding"`
	Events  []FindingEvent `json:"events"`
}
type ReviewProofPack struct {
	ReviewID    string                 `json:"review_id"`
	WorkspaceID string                 `json:"workspace_id"`
	GeneratedAt string                 `json:"generated_at"`
	Summary     ReviewProofPackSummary `json:"summary"`
	Findings    []ReviewProofPackEntry `json:"findings"`
	RepoRules   []RepoRule             `json:"repo_rules"`
}
type ReviewProofPackExport struct {
	ID        string `json:"id"`
	ReviewID  string `json:"review_id"`
	Format    string `json:"format"`
	Markdown  string `json:"markdown"`
	CreatedAt string `json:"created_at"`
}

// Rust Vec/BTreeMap values always serialize as collections, including their
// empty/default state. Preserve that shape for Go callers' zero-value DTOs.
func (s ReviewProofPackSummary) MarshalJSON() ([]byte, error) {
	type wire ReviewProofPackSummary
	if s.ByStatus == nil {
		s.ByStatus = map[string]uint64{}
	}
	if s.BySeverity == nil {
		s.BySeverity = map[string]uint64{}
	}
	return json.Marshal(wire(s))
}
func (s FindingDetail) MarshalJSON() ([]byte, error) {
	type wire FindingDetail
	if s.Events == nil {
		s.Events = []FindingEvent{}
	}
	return orderedjson.Marshal(wire(s))
}
func (s ReviewProofPackEntry) MarshalJSON() ([]byte, error) {
	type wire ReviewProofPackEntry
	if s.Events == nil {
		s.Events = []FindingEvent{}
	}
	return json.Marshal(wire(s))
}
func (s ReviewProofPack) MarshalJSON() ([]byte, error) {
	type wire ReviewProofPack
	if s.Findings == nil {
		s.Findings = []ReviewProofPackEntry{}
	}
	if s.RepoRules == nil {
		s.RepoRules = []RepoRule{}
	}
	return json.Marshal(wire(s))
}
