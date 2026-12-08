package proof

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
)

type ArtifactPreview struct {
	Artifact   Artifact
	ContentLen int64
}

func (r *Repository) ListArtifactsPreview(ctx context.Context, pack string, capChars uint64) ([]ArtifactPreview, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT id,proof_pack_id,workspace_id,kind,title,substr(content_ref,1,?),status,metadata_json,content_sha256,created_by,created_at,updated_at,COALESCE(length(CAST(content_ref AS BLOB)),0) FROM proof_artifacts WHERE proof_pack_id=? ORDER BY created_at ASC", int64(capChars), pack)
	if e != nil {
		return nil, storageError("list proof artifact previews", e)
	}
	defer rows.Close()
	out := []ArtifactPreview{}
	for rows.Next() {
		var a Artifact
		var raw string
		var length int64
		e = rows.Scan(&a.ID, &a.ProofPackID, &a.WorkspaceID, &a.Kind, &a.Title, &a.ContentRef, &a.Status, &raw, &a.ContentSHA256, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt, &length)
		if e != nil {
			return nil, e
		}
		if !a.Kind.Valid() || !a.Status.Valid() {
			return nil, core.Error{Kind: core.Internal, Detail: "bad artifact kind or status"}
		}
		a.Metadata, _ = orderedjson.Decode([]byte(raw))
		out = append(out, ArtifactPreview{a, length})
	}
	return out, rows.Err()
}
func (r *Repository) AddArtifact(ctx context.Context, pack, workspace string, kind ArtifactKind, title string, content *string, status ArtifactStatus, metadata any, by string) (Artifact, error) {
	encoded, e := orderedjson.Marshal(metadata)
	if e != nil {
		return Artifact{}, storageError("serialize artifact metadata", e)
	}
	sha := artifactSHA(content, metadata)
	id, now := core.NewID(), chronotime.Now().RFC3339()
	e = r.write(ctx, "add proof artifact", "INSERT INTO proof_artifacts(id,proof_pack_id,workspace_id,kind,title,content_ref,status,metadata_json,content_sha256,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", id, pack, workspace, kind, title, content, status, string(encoded), sha, by, now, now)
	if e != nil {
		return Artifact{}, e
	}
	return r.GetArtifact(ctx, id)
}
