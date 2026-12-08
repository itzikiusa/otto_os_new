package proofhttp

import "otto/internal/proof"

type PackResponse struct {
	proof.Pack
	Badges        []proof.Badge `json:"badges"`
	ArtifactCount uint32        `json:"artifact_count"`
}
type DetailResponse struct {
	Pack         proof.Pack         `json:"pack"`
	Badges       []proof.Badge      `json:"badges"`
	Artifacts    []ArtifactView     `json:"artifacts"`
	Children     []PackResponse     `json:"children"`
	DoneContract proof.DoneContract `json:"done_contract"`
	Snapshots    []SnapshotMeta     `json:"snapshots"`
}
type SnapshotMeta struct {
	ID          string `json:"id"`
	ProofPackID string `json:"proof_pack_id"`
	Seq         int64  `json:"seq"`
	SHA256      string `json:"sha256"`
	Status      string `json:"status"`
	DoneScore   uint8  `json:"done_score"`
	RiskScore   uint8  `json:"risk_score"`
	Note        string `json:"note"`
	CreatedBy   string `json:"created_by"`
	CreatedAt   string `json:"created_at"`
}

func snapshotMeta(s proof.Snapshot) SnapshotMeta {
	return SnapshotMeta{s.ID, s.ProofPackID, s.Seq, s.SHA256, s.Status, s.DoneScore, s.RiskScore, s.Note, s.CreatedBy, s.CreatedAt}
}
