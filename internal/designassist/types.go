package designassist

import (
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/designhall"
)

type Turn struct {
	TurnID              string                  `json:"turn_id"`
	ArtifactID          string                  `json:"artifact_id"`
	WorkspaceID         string                  `json:"workspace_id"`
	Mode                string                  `json:"mode"`
	Status              string                  `json:"status"`
	Branch              string                  `json:"branch"`
	Direction           *string                 `json:"direction"`
	Provider            string                  `json:"provider"`
	SessionID           *string                 `json:"session_id"`
	BaseVersionID       *string                 `json:"base_version_id"`
	VersionID           *string                 `json:"version_id"`
	References          []designhall.OfferedRef `json:"references"`
	Cited               []designhall.CitedRef   `json:"cited"`
	UnverifiedCitations []string                `json:"unverified_citations"`
	TeamRules           []string                `json:"team_rules"`
	Findings            []json.RawMessage       `json:"findings"`
	Message             *string                 `json:"message"`
	Error               *string                 `json:"error"`
	StartedAt           chronotime.Time         `json:"started_at"`
	FinishedAt          *chronotime.Time        `json:"finished_at"`
}

func ptr[T any](v T) *T { return &v }
func copyPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	return ptr(*p)
}
func cloneOffered(v []designhall.OfferedRef) []designhall.OfferedRef {
	out := append([]designhall.OfferedRef{}, v...)
	for i := range out {
		out[i].VersionID = copyPtr(out[i].VersionID)
		out[i].Seq = copyPtr(out[i].Seq)
	}
	return out
}
func cloneCited(v []designhall.CitedRef) []designhall.CitedRef {
	out := append([]designhall.CitedRef{}, v...)
	for i := range out {
		out[i].VersionID = copyPtr(out[i].VersionID)
		out[i].Seq = copyPtr(out[i].Seq)
	}
	return out
}
func cloneTurn(t Turn) Turn {
	t.Direction = copyPtr(t.Direction)
	t.SessionID = copyPtr(t.SessionID)
	t.BaseVersionID = copyPtr(t.BaseVersionID)
	t.VersionID = copyPtr(t.VersionID)
	t.References = cloneOffered(t.References)
	t.Cited = cloneCited(t.Cited)
	t.UnverifiedCitations = append([]string{}, t.UnverifiedCitations...)
	t.TeamRules = append([]string{}, t.TeamRules...)
	findings := make([]json.RawMessage, len(t.Findings))
	for i, b := range t.Findings {
		findings[i] = append(json.RawMessage(nil), b...)
	}
	t.Findings = findings
	t.Message = copyPtr(t.Message)
	t.Error = copyPtr(t.Error)
	t.FinishedAt = copyPtr(t.FinishedAt)
	return t
}
func newTurn(id string, a designhall.DesignArtifact, mode Mode, branch string, direction *string, provider string, base *string, offered []designhall.OfferedRef, rules [][2]string) Turn {
	keys := []string{}
	for _, r := range rules {
		keys = append(keys, r[0])
	}
	return Turn{TurnID: id, ArtifactID: a.ID, WorkspaceID: a.WorkspaceID, Mode: string(mode), Status: "starting", Branch: branch, Direction: copyPtr(direction), Provider: provider, BaseVersionID: copyPtr(base), References: cloneOffered(offered), Cited: []designhall.CitedRef{}, UnverifiedCitations: []string{}, TeamRules: keys, Findings: []json.RawMessage{}, StartedAt: chronotime.Now()}
}

type VariantRun struct {
	RunID             string                     `json:"run_id"`
	ArtifactID        string                     `json:"artifact_id"`
	BaseVersionID     *string                    `json:"base_version_id"`
	Status            string                     `json:"status"`
	Versions          []designhall.DesignVersion `json:"versions"`
	AcceptedVersionID *string                    `json:"accepted_version_id"`
	Turns             []Turn                     `json:"turns"`
}
type VariantAcceptResponse struct {
	Artifact           designhall.DesignArtifact `json:"artifact"`
	Version            designhall.DesignVersion  `json:"version"`
	RunID              string                    `json:"run_id"`
	AcceptedVersionID  string                    `json:"accepted_version_id"`
	RejectedVersionIDs []string                  `json:"rejected_version_ids"`
}
