package designhall

import (
	"context"
	"fmt"

	"otto/internal/core"
)

// InsertArtifact inserts source metadata only: head/version/content are absent.
// It does not promise a blob exists; the content service owns that acceptance.
func (s *Store) InsertArtifact(ctx context.Context, a NewArtifactRow) error {
	created := nowStamp()
	if a.CreatedAt != nil {
		created = Stamp(*a.CreatedAt)
	}
	meta, e := valueString(a.Meta)
	if e != nil {
		return e
	}
	_, e = s.pool.Writer.ExecContext(ctx, `INSERT INTO design_artifacts(id,project_id,workspace_id,studio,format,mime,title,status,head_version_id,approved_version_id,tags_json,thumb_blob,meta_json,source_kind,source_id,created_by,created_by_kind,created_session_id,created_at,updated_at)VALUES(?,?,?,?,?,?,?,?,NULL,NULL,?,NULL,?,?,?,?,?,?,?,?)`, a.ID, a.ProjectID, a.WorkspaceID, a.Studio, a.Format, a.Mime, a.Title, a.Status, tagsString(a.Tags), meta, a.SourceKind, a.SourceID, a.CreatedBy, a.CreatedByKind, a.CreatedSessionID, created, created)
	if e != nil {
		if unique(e) {
			return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("a design artifact already mirrors %s %s", debugOption(a.SourceKind), debugOption(a.SourceID))}
		}
		return databaseError("design.artifact.insert", e)
	}
	return nil
}
func (s *Store) WriteArtifactMeta(ctx context.Context, a DesignArtifact) (DesignArtifact, error) {
	meta, e := valueString(a.Meta)
	if e != nil {
		return DesignArtifact{}, e
	}
	r, e := s.pool.Writer.ExecContext(ctx, `UPDATE design_artifacts SET title=?,project_id=?,studio=?,status=?,tags_json=?,thumb_blob=?,meta_json=?,updated_at=? WHERE id=?`, a.Title, a.ProjectID, a.Studio, a.Status, tagsString(a.Tags), a.ThumbBlob, meta, nowStamp(), a.ID)
	if e != nil {
		return DesignArtifact{}, databaseError("design.artifact.update", e)
	}
	n, e := r.RowsAffected()
	if e != nil {
		return DesignArtifact{}, databaseError("design.artifact.update", e)
	}
	if n == 0 {
		return DesignArtifact{}, core.Error{Kind: core.NotFound, Detail: "design artifact " + a.ID}
	}
	return s.RequireArtifact(ctx, a.ID)
}
func (s *Store) SetThumbBlob(ctx context.Context, id, sha string) error {
	r, e := s.pool.Writer.ExecContext(ctx, `UPDATE design_artifacts SET thumb_blob=? WHERE id=?`, sha, id)
	if e != nil {
		return databaseError("design.artifact.thumb", e)
	}
	n, e := r.RowsAffected()
	if e != nil {
		return databaseError("design.artifact.thumb", e)
	}
	if n == 0 {
		return core.Error{Kind: core.NotFound, Detail: "design artifact " + id}
	}
	return nil
}
func (s *Store) SetApproved(ctx context.Context, id, version, status string) error {
	r, e := s.pool.Writer.ExecContext(ctx, `UPDATE design_artifacts SET approved_version_id=?,status=?,updated_at=? WHERE id=? AND EXISTS(SELECT 1 FROM design_versions WHERE id=? AND artifact_id=?)`, version, status, nowStamp(), id, version, id)
	if e != nil {
		return databaseError("design.artifact.approve", e)
	}
	n, e := r.RowsAffected()
	if e != nil {
		return databaseError("design.artifact.approve", e)
	}
	if n == 0 {
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("artifact %s or version %s no longer exists; reload", id, version)}
	}
	return nil
}
