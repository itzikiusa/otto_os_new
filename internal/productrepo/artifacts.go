package productrepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"time"
)

func optionalRow[T any](ctx context.Context, r *Repository, label, query string, scan func(rowScanner, string) (T, error), args ...any) (*T, error) {
	v, e := scan(r.store.Reader.QueryRowContext(ctx, query, args...), label)
	if e != nil {
		var c core.Error
		if errors.As(e, &c) && c.Kind == core.NotFound {
			return nil, nil
		}
		return nil, e
	}
	return &v, nil
}
func required[T any](v *T, e error, label, id string) (T, error) {
	if e != nil {
		var z T
		return z, e
	}
	if v == nil {
		var z T
		return z, core.Error{Kind: core.NotFound, Detail: label + " " + id}
	}
	return *v, nil
}
func (r *Repository) CreateAttachment(ctx context.Context, a NewAttachment) (ProductAttachment, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	e := r.write(ctx, "create attachment", `INSERT INTO product_attachments(id,story_id,workspace_id,filename,mime,size_bytes,sha256,storage_path,kind,source,meta_json,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, a.StoryID, a.WorkspaceID, a.Filename, a.Mime, a.SizeBytes, a.SHA256, a.StoragePath, a.Kind, a.Source, a.MetaJSON, a.CreatedBy, now, now)
	if e != nil {
		return ProductAttachment{}, e
	}
	return r.attachmentRequired(ctx, id)
}
func (r *Repository) GetAttachment(ctx context.Context, id string) (*ProductAttachment, error) {
	return optionalRow(ctx, r, "get attachment", `SELECT `+ProductAttachmentColumns+` FROM product_attachments WHERE id=?`, scanProductAttachment, id)
}
func (r *Repository) attachmentRequired(ctx context.Context, id string) (ProductAttachment, error) {
	v, e := r.GetAttachment(ctx, id)
	return required(v, e, "attachment", id)
}
func (r *Repository) ListAttachmentsForStory(ctx context.Context, story string) ([]ProductAttachment, error) {
	return queryList(ctx, r, "list attachments for story", `SELECT `+ProductAttachmentColumns+` FROM product_attachments WHERE story_id=? ORDER BY created_at ASC`, scanProductAttachment, story)
}
func (r *Repository) UpdateAttachment(ctx context.Context, id string, p AttachmentPatch) (ProductAttachment, error) {
	v, e := r.attachmentRequired(ctx, id)
	if e != nil {
		return v, e
	}
	assign(&v.Kind, p.Kind)
	assign(&v.Filename, p.Filename)
	e = r.write(ctx, "update attachment", `UPDATE product_attachments SET kind=?,filename=?,updated_at=? WHERE id=?`, v.Kind, v.Filename, chronotime.Now().RFC3339(), id)
	if e != nil {
		return v, e
	}
	return r.attachmentRequired(ctx, id)
}
func (r *Repository) PublishAttachmentContent(ctx context.Context, previous ProductAttachment, path string, size int64, sha string, conditional bool, meta *string) (out ProductAttachment, err error) {
	minimum, e := previous.UpdatedAt.CheckedAdd(chronotime.DeltaFromDuration(time.Microsecond))
	if e != nil {
		return out, e
	}
	now := chronotime.Now()
	if now.Before(minimum) {
		now = minimum
	}
	var expected *string
	if conditional {
		v := previous.UpdatedAt.RFC3339()
		expected = &v
	}
	err = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var e error
		out, e = scanProductAttachment(tx.QueryRowContext(ctx, `UPDATE product_attachments SET storage_path=?,size_bytes=?,sha256=?,meta_json=?,updated_at=? WHERE id=? AND(? IS NULL OR(updated_at=? AND storage_path=?)) RETURNING `+ProductAttachmentColumns, path, size, sha, meta, now.RFC3339(), previous.ID, expected, expected, previous.StoragePath), "publish attachment content")
		return e
	})
	if err != nil {
		var c core.Error
		if errors.As(err, &c) {
			if c.Kind == core.NotFound {
				return out, core.Error{Kind: core.Conflict, Detail: "attachment changed or was deleted; reload before saving"}
			}
			return out, err
		}
		return out, dbError("publish attachment content", err)
	}
	return
}
func (r *Repository) DeleteAttachment(ctx context.Context, id string) error {
	return r.write(ctx, "delete attachment", `DELETE FROM product_attachments WHERE id=?`, id)
}
func (r *Repository) CreateAnnotation(ctx context.Context, a NewAnnotation) (MockupAnnotation, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	e := r.write(ctx, "create annotation", `INSERT INTO product_mockup_annotations(id,attachment_id,story_id,workspace_id,x_pct,y_pct,body,resolved,author_id,created_at,updated_at) VALUES(?,?,?,?,?,?,?,0,?,?,?)`, id, a.AttachmentID, a.StoryID, a.WorkspaceID, a.XPct, a.YPct, a.Body, a.AuthorID, now, now)
	if e != nil {
		return MockupAnnotation{}, e
	}
	return r.annotationRequired(ctx, id)
}
func (r *Repository) GetAnnotation(ctx context.Context, id string) (*MockupAnnotation, error) {
	return optionalRow(ctx, r, "get annotation", `SELECT `+MockupAnnotationColumns+` FROM product_mockup_annotations WHERE id=?`, scanMockupAnnotation, id)
}
func (r *Repository) annotationRequired(ctx context.Context, id string) (MockupAnnotation, error) {
	v, e := r.GetAnnotation(ctx, id)
	return required(v, e, "annotation", id)
}
func (r *Repository) ListAnnotationsForAttachment(ctx context.Context, id string) ([]MockupAnnotation, error) {
	return queryList(ctx, r, "list annotations for attachment", `SELECT `+MockupAnnotationColumns+` FROM product_mockup_annotations WHERE attachment_id=? ORDER BY created_at ASC`, scanMockupAnnotation, id)
}
func (r *Repository) UpdateAnnotation(ctx context.Context, id string, p AnnotationPatch) (MockupAnnotation, error) {
	v, e := r.annotationRequired(ctx, id)
	if e != nil {
		return v, e
	}
	assign(&v.Body, p.Body)
	assign(&v.Resolved, p.Resolved)
	e = r.write(ctx, "update annotation", `UPDATE product_mockup_annotations SET body=?,resolved=?,updated_at=? WHERE id=?`, v.Body, v.Resolved, chronotime.Now().RFC3339(), id)
	if e != nil {
		return v, e
	}
	return r.annotationRequired(ctx, id)
}
func (r *Repository) DeleteAnnotation(ctx context.Context, id string) error {
	return r.write(ctx, "delete annotation", `DELETE FROM product_mockup_annotations WHERE id=?`, id)
}
