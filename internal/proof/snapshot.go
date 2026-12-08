package proof

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
)

type Snapshot struct {
	ID          string `json:"id"`
	ProofPackID string `json:"proof_pack_id"`
	WorkspaceID string `json:"workspace_id"`
	Seq         int64  `json:"seq"`
	SHA256      string `json:"sha256"`
	Status      string `json:"status"`
	DoneScore   uint8  `json:"done_score"`
	RiskScore   uint8  `json:"risk_score"`
	BundleJSON  string `json:"bundle_json"`
	ReportMD    string `json:"report_md"`
	ReportHTML  string `json:"report_html"`
	Note        string `json:"note"`
	CreatedBy   string `json:"created_by"`
	CreatedAt   string `json:"created_at"`
}

const snapshotColumns = "id,proof_pack_id,workspace_id,seq,sha256,status,done_score,risk_score,bundle_json,report_md,report_html,note,created_by,created_at"
const snapshotMetaColumns = "id,proof_pack_id,workspace_id,seq,sha256,status,done_score,risk_score,'','','',note,created_by,created_at"

func scanSnapshot(row scanner) (Snapshot, error) {
	var s Snapshot
	var done, risk int64
	err := row.Scan(&s.ID, &s.ProofPackID, &s.WorkspaceID, &s.Seq, &s.SHA256, &s.Status, &done, &risk, &s.BundleJSON, &s.ReportMD, &s.ReportHTML, &s.Note, &s.CreatedBy, &s.CreatedAt)
	s.DoneScore = uint8(min(max(done, 0), 100))
	s.RiskScore = uint8(min(max(risk, 0), 100))
	return s, err
}
func (r *Repository) GetSnapshot(ctx context.Context, id string) (Snapshot, error) {
	s, e := scanSnapshot(r.store.Reader.QueryRowContext(ctx, "SELECT "+snapshotColumns+" FROM proof_snapshots WHERE id=?", id))
	if e != nil {
		return s, storageError("get proof snapshot", e)
	}
	return s, nil
}
func (r *Repository) ListSnapshots(ctx context.Context, pack string) ([]Snapshot, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+snapshotMetaColumns+" FROM proof_snapshots WHERE proof_pack_id=? ORDER BY seq DESC", pack)
	if e != nil {
		return nil, storageError("list proof snapshots", e)
	}
	defer rows.Close()
	out := []Snapshot{}
	for rows.Next() {
		s, e := scanSnapshot(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
func (r *Repository) CreateSnapshot(ctx context.Context, row Snapshot) (Snapshot, error) {
	row.ID = core.NewID()
	row.CreatedAt = chronotime.Now().RFC3339()
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq),0)+1 FROM proof_snapshots WHERE proof_pack_id=?", row.ProofPackID).Scan(&row.Seq); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO proof_snapshots("+snapshotColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)", row.ID, row.ProofPackID, row.WorkspaceID, row.Seq, row.SHA256, row.Status, row.DoneScore, row.RiskScore, row.BundleJSON, row.ReportMD, row.ReportHTML, row.Note, row.CreatedBy, row.CreatedAt)
		return err
	})
	if e != nil {
		return Snapshot{}, storageError("create proof snapshot", e)
	}
	return r.GetSnapshot(ctx, row.ID)
}
func (s *Service) PolicyForPack(ctx context.Context, pack Pack) DoneContractPolicy {
	policy := DoneContractPolicy{}
	if pack.RepoID != nil {
		if config, err := s.repo.RepoProofConfig(ctx, *pack.RepoID); err == nil {
			policy = policy.WithRepo(config)
		}
	}
	return policy
}
func (s *Service) CreateSnapshot(ctx context.Context, original Pack, note, by string) (Snapshot, error) {
	pack, err := s.repo.GetPack(ctx, original.ID)
	if err != nil {
		return Snapshot{}, err
	}
	arts, err := s.repo.ListArtifacts(ctx, pack.ID)
	if err != nil {
		return Snapshot{}, err
	}
	policy := s.PolicyForPack(ctx, pack)
	contract := ComputeDoneContract(pack, arts, policy)
	badges := []string{}
	for _, b := range ComputeBadges(pack, arts) {
		badges = append(badges, string(b))
	}
	generated := chronotime.Now().RFC3339()
	captured := make([]any, 0, len(arts))
	for _, a := range arts {
		var content any
		if a.ContentRef != nil {
			c := *a.ContentRef
			if len(c) > SnapshotArtifactCap {
				c = c[:utf8Cut(c, SnapshotArtifactCap)] + "\n…(truncated in snapshot)"
			}
			content = c
		}
		item := orderedjson.New()
		item.Set("id", a.ID)
		item.Set("kind", string(a.Kind))
		item.Set("title", a.Title)
		item.Set("status", string(a.Status))
		item.Set("content", content)
		item.Set("content_sha256", a.ContentSHA256)
		item.Set("metadata", a.Metadata)
		item.Set("created_at", a.CreatedAt)
		captured = append(captured, item)
	}
	bundle := orderedjson.New()
	bundle.Set("pack", pack)
	bundle.Set("badges", badges)
	bundle.Set("done_contract", contract)
	bundle.Set("artifacts", captured)
	bundle.Set("generated_at", generated)
	sha, err := BundleSHA256(bundle)
	if err != nil {
		return Snapshot{}, err
	}
	raw, err := orderedjson.Marshal(bundle)
	if err != nil {
		return Snapshot{}, err
	}
	view := ReportView{Pack: pack, Artifacts: arts, Contract: contract, Badges: badges, GeneratedAt: generated}
	return s.repo.CreateSnapshot(ctx, Snapshot{ProofPackID: pack.ID, WorkspaceID: pack.WorkspaceID, SHA256: sha, Status: string(pack.Status), DoneScore: contract.Score, RiskScore: pack.RiskScore, BundleJSON: string(raw), ReportMD: RenderReportMD(view), ReportHTML: RenderReportHTML(view), Note: note, CreatedBy: by})
}
func (s *Service) RenderReport(ctx context.Context, id string, html bool) (string, error) {
	pack, e := s.repo.GetPack(ctx, id)
	if e != nil {
		return "", e
	}
	arts, e := s.repo.ListArtifacts(ctx, id)
	if e != nil {
		return "", e
	}
	badges := []string{}
	for _, b := range ComputeBadges(pack, arts) {
		badges = append(badges, string(b))
	}
	v := ReportView{pack, arts, ComputeDoneContract(pack, arts, s.PolicyForPack(ctx, pack)), badges, chronotime.Now().RFC3339()}
	if html {
		return RenderReportHTML(v), nil
	}
	return RenderReportMD(v), nil
}
