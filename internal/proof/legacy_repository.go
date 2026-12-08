package proof

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/findingmodel"
)

const KeepReviewExports = 5

func (r *Repository) CreateReviewExport(ctx context.Context, review, workspace, format, content, summary, by string) (findingmodel.ReviewProofPackExport, error) {
	result := findingmodel.ReviewProofPackExport{ID: core.NewID(), ReviewID: review, Format: format, Markdown: content, CreatedAt: chronotime.Now().RFC3339()}
	_, err := r.store.Writer.ExecContext(ctx, `INSERT INTO review_proof_packs(id,review_id,workspace_id,format,content,summary_json,created_by,created_at) VALUES(?,?,?,?,?,?,?,?)`, result.ID, review, workspace, format, content, summary, by, result.CreatedAt)
	if err != nil {
		return result, storageError("create proof pack", err)
	}
	return result, nil
}
func (r *Repository) PruneReviewExports(ctx context.Context, review string, keep uint32) (uint64, error) {
	result, err := r.store.Writer.ExecContext(ctx, `DELETE FROM review_proof_packs WHERE review_id=? AND id NOT IN(SELECT id FROM review_proof_packs WHERE review_id=? ORDER BY created_at DESC,id DESC LIMIT ?)`, review, review, max(1, keep))
	if err != nil {
		return 0, storageError("prune review proof packs", err)
	}
	n, err := result.RowsAffected()
	return uint64(n), err
}
func (r *Repository) ListReviewExports(ctx context.Context, review string) ([]findingmodel.ReviewProofPackExport, error) {
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT id,review_id,format,content,created_at FROM review_proof_packs WHERE review_id=? ORDER BY created_at DESC`, review)
	if err != nil {
		return nil, storageError("list proof packs", err)
	}
	defer rows.Close()
	out := []findingmodel.ReviewProofPackExport{}
	for rows.Next() {
		var v findingmodel.ReviewProofPackExport
		if err = rows.Scan(&v.ID, &v.ReviewID, &v.Format, &v.Markdown, &v.CreatedAt); err != nil {
			return nil, storageError("list proof packs", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
