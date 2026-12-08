package proof

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"strings"
)

type Repository struct {
	store    *state.Store
	mediaDir string
}

func NewRepository(store *state.Store) *Repository { return &Repository{store: store} }
func storageError(label string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + err.Error()}
}

type scanner interface{ Scan(...any) error }

const packColumns = "id,workspace_id,work_item_kind,work_item_id,title,status,summary,risk_score,done_score,parent_pack_id,repo_id,pr_number,waived_by,waived_reason,waived_at,archived_at,created_by,created_at,updated_at"
const artifactColumns = "id,proof_pack_id,workspace_id,kind,title,content_ref,status,metadata_json,content_sha256,created_by,created_at,updated_at"
const artifactMetaColumns = "id,proof_pack_id,workspace_id,kind,title,NULL,status,metadata_json,content_sha256,created_by,created_at,updated_at"

func scanPack(row scanner) (Pack, error) {
	var p Pack
	var risk, done int64
	err := row.Scan(&p.ID, &p.WorkspaceID, &p.WorkItemKind, &p.WorkItemID, &p.Title, &p.Status, &p.Summary, &risk, &done, &p.ParentPackID, &p.RepoID, &p.PRNumber, &p.WaivedBy, &p.WaivedReason, &p.WaivedAt, &p.ArchivedAt, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return p, err
	}
	if !p.WorkItemKind.Valid() {
		return p, core.Error{Kind: core.Internal, Detail: "bad work_item_kind '" + string(p.WorkItemKind) + "'"}
	}
	if !p.Status.Valid() {
		return p, core.Error{Kind: core.Internal, Detail: "bad proof status '" + string(p.Status) + "'"}
	}
	p.RiskScore = uint8(min(max(risk, 0), 100))
	p.DoneScore = uint8(min(max(done, 0), 100))
	return p, nil
}
func scanArtifact(row scanner) (Artifact, error) {
	var a Artifact
	var metadata string
	err := row.Scan(&a.ID, &a.ProofPackID, &a.WorkspaceID, &a.Kind, &a.Title, &a.ContentRef, &a.Status, &metadata, &a.ContentSHA256, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return a, err
	}
	if !a.Kind.Valid() {
		return a, core.Error{Kind: core.Internal, Detail: "bad artifact kind '" + string(a.Kind) + "'"}
	}
	if !a.Status.Valid() {
		return a, core.Error{Kind: core.Internal, Detail: "bad artifact status '" + string(a.Status) + "'"}
	}
	a.Metadata, _ = orderedjson.Decode([]byte(metadata))
	return a, nil
}
func (r *Repository) GetPack(ctx context.Context, id string) (Pack, error) {
	p, e := scanPack(r.store.Reader.QueryRowContext(ctx, "SELECT "+packColumns+" FROM proof_packs WHERE id=?", id))
	if e != nil {
		return p, storageError("get proof pack", e)
	}
	return p, nil
}
func (r *Repository) FindByWorkItem(ctx context.Context, kind WorkItemKind, item string) (*Pack, error) {
	p, e := scanPack(r.store.Reader.QueryRowContext(ctx, "SELECT "+packColumns+" FROM proof_packs WHERE work_item_kind=? AND work_item_id=? LIMIT 1", kind, item))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, storageError("find proof pack by work item", e)
	}
	return &p, nil
}
func (r *Repository) EnsurePack(ctx context.Context, workspace string, kind WorkItemKind, item, title, by string) (Pack, error) {
	var result Pack
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		p, err := scanPack(tx.QueryRowContext(ctx, "SELECT "+packColumns+" FROM proof_packs WHERE work_item_kind=? AND work_item_id=? LIMIT 1", kind, item))
		if err == nil {
			result = p
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := chronotime.Now().RFC3339()
		id := core.NewID()
		_, err = tx.ExecContext(ctx, "INSERT INTO proof_packs(id,workspace_id,work_item_kind,work_item_id,title,status,summary,risk_score,created_by,created_at,updated_at) VALUES(?,?,?,?,?,'missing','',0,?,?,?)", id, workspace, kind, item, title, by, now, now)
		if err != nil {
			return err
		}
		result, err = scanPack(tx.QueryRowContext(ctx, "SELECT "+packColumns+" FROM proof_packs WHERE id=?", id))
		return err
	})
	if err != nil {
		return result, storageError("ensure proof pack", err)
	}
	return result, nil
}
func (r *Repository) GetArtifact(ctx context.Context, id string) (Artifact, error) {
	a, e := scanArtifact(r.store.Reader.QueryRowContext(ctx, "SELECT "+artifactColumns+" FROM proof_artifacts WHERE id=?", id))
	if e != nil {
		return a, storageError("get proof artifact", e)
	}
	return a, nil
}
func (r *Repository) ListArtifacts(ctx context.Context, pack string) ([]Artifact, error) {
	return r.listArtifacts(ctx, pack, false)
}
func (r *Repository) ListArtifactsMeta(ctx context.Context, pack string) ([]Artifact, error) {
	return r.listArtifacts(ctx, pack, true)
}
func (r *Repository) listArtifacts(ctx context.Context, pack string, meta bool) ([]Artifact, error) {
	cols := artifactColumns
	if meta {
		cols = artifactMetaColumns
	}
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+cols+" FROM proof_artifacts WHERE proof_pack_id=? ORDER BY created_at ASC", pack)
	if e != nil {
		return nil, storageError("list proof artifacts", e)
	}
	defer rows.Close()
	out := []Artifact{}
	for rows.Next() {
		a, e := scanArtifact(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
func artifactSHA(content *string, metadata any) *string {
	kind, ok := metaString(Artifact{Metadata: metadata}, "ref_kind")
	if !ok {
		kind = "inline"
	}
	if content != nil && kind == "inline" {
		sha := ContentSHA256(*content)
		return &sha
	}
	return nil
}
func (r *Repository) UpsertArtifactByTitle(ctx context.Context, pack, workspace string, kind ArtifactKind, title string, content *string, status ArtifactStatus, metadata any, by string) (Artifact, error) {
	encoded, e := orderedjson.Marshal(metadata)
	if e != nil {
		return Artifact{}, storageError("serialize artifact metadata", e)
	}
	sha := artifactSHA(content, metadata)
	id := ""
	e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, "SELECT id FROM proof_artifacts WHERE proof_pack_id=? AND kind=? AND title=? LIMIT 1", pack, kind, title).Scan(&id)
		now := chronotime.Now().RFC3339()
		if err == nil {
			_, err = tx.ExecContext(ctx, "UPDATE proof_artifacts SET content_ref=?,status=?,metadata_json=?,content_sha256=?,created_by=?,updated_at=? WHERE id=?", content, status, string(encoded), sha, by, now, id)
			return err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		id = core.NewID()
		_, err = tx.ExecContext(ctx, "INSERT INTO proof_artifacts(id,proof_pack_id,workspace_id,kind,title,content_ref,status,metadata_json,content_sha256,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", id, pack, workspace, kind, title, content, status, string(encoded), sha, by, now, now)
		return err
	})
	if e != nil {
		return Artifact{}, storageError("upsert proof artifact", e)
	}
	return r.GetArtifact(ctx, id)
}
func (r *Repository) SetStatusRiskDone(ctx context.Context, id string, status ProofStatus, risk, done uint8) error {
	return r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "UPDATE proof_packs SET status=?,risk_score=?,done_score=?,updated_at=? WHERE id=?", status, risk, done, chronotime.Now().RFC3339(), id)
		return e
	})
}
func (r *Repository) RepoProofConfig(ctx context.Context, id string) (RepoProofConfig, error) {
	var raw string
	err := r.store.Reader.QueryRowContext(ctx, "SELECT proof_config_json FROM repos WHERE id=?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return RepoProofConfig{}, nil
	}
	if err != nil {
		return RepoProofConfig{}, storageError("get repo proof config", err)
	}
	if strings.TrimSpace(raw) == "" {
		return RepoProofConfig{}, nil
	}
	config, err := decodeRepoConfig([]byte(raw))
	if err != nil {
		return config, core.Error{Kind: core.Internal, Detail: "bad proof_config_json: " + err.Error()}
	}
	return config, nil
}
