// Package findingsrepo ports the source detection/workflow repositories. Access
// policy belongs to the source-equivalent caller; no ambient profile is opened.
package findingsrepo

import (
	"encoding/json"
	"fmt"
)

type FindingState string

const (
	StateOpen      FindingState = "open"
	StateFixing    FindingState = "fixing"
	StateResolved  FindingState = "resolved"
	StateRegressed FindingState = "regressed"
	StateDeclined  FindingState = "declined"
)

func ParseState(s string) (FindingState, bool) {
	v := FindingState(s)
	switch v {
	case StateOpen, StateFixing, StateResolved, StateRegressed, StateDeclined:
		return v, true
	}
	return "", false
}
func (s *FindingState) UnmarshalJSON(b []byte) error {
	var raw string
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	v, ok := ParseState(raw)
	if !ok {
		return fmt.Errorf("unknown finding state %q", raw)
	}
	*s = v
	return nil
}

type ReviewFindingRow struct {
	ID           string       `json:"id"`
	ReviewID     string       `json:"review_id"`
	Fingerprint  string       `json:"fingerprint"`
	Path         *string      `json:"path"`
	Line         *int64       `json:"line"`
	Severity     string       `json:"severity"`
	Category     *string      `json:"category"`
	Body         string       `json:"body"`
	State        FindingState `json:"state"`
	FixSessionID *string      `json:"fix_session_id"`
	UpdatedAt    string       `json:"updated_at"`
}
type NewFinding struct {
	ReviewID, WorkspaceID, RepoID                string
	PRNumber                                     *uint64
	Path                                         *string
	Line, LineEnd                                *int64
	Severity                                     string
	Category                                     *string
	Title, Body, Evidence, AgentReasoningSummary string
	SuggestedFix, ProducedByAgent                *string
	Reviewer, Fingerprint, RunID                 string
}
type FindingPatch struct {
	LinkedCommit, LinkedTest, JiraKey, JiraURL, FixSessionID, RepoRuleID *string
	RequiresHumanApproval                                                *bool
	ApprovedBy, ApprovedAt, ApprovalDecision, Reviewer, ProducedByAgent  *string
}
