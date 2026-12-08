package designhall

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"otto/internal/core"
)

const versionSelect = `SELECT v.id,v.artifact_id,v.seq,v.parent_version_id,v.branch,v.blob_sha256,v.size_bytes,v.kind,v.author_kind,v.author_id,v.session_id,v.message,v.provenance_json,v.created_at,(SELECT COALESCE(NULLIF(u.display_name,''),u.username) FROM users u WHERE u.id=v.author_id) FROM design_versions v`

func scanVersion(row rowScanner) (*DesignVersion, error) {
	var v DesignVersion
	var provenance, created string
	var authorName nullableTextProjection
	e := row.Scan(&v.ID, &v.ArtifactID, &v.Seq, &v.ParentVersionID, &v.Branch, &v.BlobSHA256, &v.SizeBytes, &v.Kind, &v.AuthorKind, &v.AuthorID, &v.SessionID, &v.Message, &provenance, &created, &authorName)
	if e != nil {
		return nil, e
	}
	v.AuthorName = authorName.value
	v.Provenance = jsonOr(provenance, []byte(`{}`))
	v.CreatedAt, e = timestamp(created)
	if e != nil {
		return nil, e
	}
	return &v, nil
}
func (s *Store) GetVersion(ctx context.Context, id string) (*DesignVersion, error) {
	v, e := scanVersion(s.pool.Reader.QueryRowContext(ctx, versionSelect+` WHERE v.id=?`, id))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, wrapDB("design.version.get", e)
	}
	return v, nil
}
func (s *Store) GetVersionBySeq(ctx context.Context, id string, seq int64) (*DesignVersion, error) {
	v, e := scanVersion(s.pool.Reader.QueryRowContext(ctx, versionSelect+` WHERE v.artifact_id=? AND v.seq=?`, id, seq))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, wrapDB("design.version.by_seq", e)
	}
	return v, nil
}
func (s *Store) versionRows(ctx context.Context, label, q string, args ...any) ([]DesignVersion, error) {
	rows, e := s.pool.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, databaseError(label, e)
	}
	defer rows.Close()
	out := []DesignVersion{}
	for rows.Next() {
		v, e := scanVersion(rows)
		if e != nil {
			return nil, wrapDB(label, e)
		}
		out = append(out, *v)
	}
	if e = rows.Err(); e != nil {
		return nil, databaseError(label, e)
	}
	return out, nil
}
func (s *Store) ListVersions(ctx context.Context, id string, kind *string, limit, offset int64) ([]DesignVersion, error) {
	if limit <= 0 {
		limit = 200
	} else if limit > 1000 {
		limit = 1000
	}
	if offset < 0 {
		offset = 0
	}
	return s.versionRows(ctx, "design.version.list", versionSelect+` WHERE v.artifact_id=? AND(? IS NULL OR v.kind=?) ORDER BY v.seq DESC LIMIT ? OFFSET ?`, id, kind, kind, limit, offset)
}
func (s *Store) VersionsOnBranchPrefix(ctx context.Context, id, prefix string) ([]DesignVersion, error) {
	return s.versionRows(ctx, "design.version.branch", versionSelect+` WHERE v.artifact_id=?1 AND substr(v.branch,1,length(?2))=?2 ORDER BY v.seq LIMIT 1000`, id, prefix)
}

// CommitVersion records immutable version METADATA and atomically moves head.
// Source Store accepts hash references; only the separate content service can
// establish bytes persisted. nil base is unconditional; &"" expects no head.
func (s *Store) CommitVersion(ctx context.Context, v NewVersion, base *string) (DesignVersion, error) {
	return s.insertVersion(ctx, v, base, false)
}
func (s *Store) InsertSideVersion(ctx context.Context, v NewVersion, parent *string) (DesignVersion, error) {
	if v.Branch == "" || v.Branch == "main" {
		return DesignVersion{}, core.Error{Kind: core.Invalid, Detail: "a side version needs a non-main branch"}
	}
	return s.insertVersion(ctx, v, parent, true)
}
func (s *Store) insertVersion(ctx context.Context, input NewVersion, base *string, side bool) (DesignVersion, error) {
	id, stamp := core.NewID(), nowStamp()
	label := "design.commit"
	if side {
		label = "design.side"
	}
	provenance, e := valueString(input.Provenance)
	if e != nil {
		return DesignVersion{}, e
	}
	var seq int64
	var parent *string
	e = s.write(ctx, label+".begin", label, func(tx *sql.Tx) error {
		if side {
			r, e := tx.ExecContext(ctx, `UPDATE design_artifacts SET updated_at=updated_at WHERE id=?`, input.ArtifactID)
			if e != nil {
				return databaseError("design.side.lock", e)
			}
			n, e := r.RowsAffected()
			if e != nil {
				return databaseError("design.side.lock", e)
			}
			if n == 0 {
				return core.Error{Kind: core.NotFound, Detail: "design artifact " + input.ArtifactID}
			}
			if base != nil && *base != "" {
				p := *base
				parent = &p
			}
		} else {
			check := int64(0)
			baseValue := ""
			if base != nil {
				check = 1
				baseValue = *base
			}
			r, e := tx.ExecContext(ctx, `UPDATE design_artifacts SET head_version_id=?,updated_at=? WHERE id=? AND(?=0 OR COALESCE(head_version_id,'')=?)`, id, stamp, input.ArtifactID, check, baseValue)
			if e != nil {
				return databaseError("design.commit.head", e)
			}
			n, e := r.RowsAffected()
			if e != nil {
				return databaseError("design.commit.head", e)
			}
			if n == 0 {
				var head *string
				e = tx.QueryRowContext(ctx, `SELECT head_version_id FROM design_artifacts WHERE id=?`, input.ArtifactID).Scan(&head)
				if errors.Is(e, sql.ErrNoRows) {
					return core.Error{Kind: core.NotFound, Detail: "design artifact " + input.ArtifactID}
				}
				if e != nil {
					return databaseError("design.commit.probe", e)
				}
				current := "(none)"
				if head != nil {
					current = *head
				}
				expected := baseValue
				if expected == "" {
					expected = "(none)"
				}
				return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("design artifact %s changed: head is %s but the save was based on %s; reload before saving", input.ArtifactID, current, expected)}
			}
			e = tx.QueryRowContext(ctx, `SELECT id FROM design_versions WHERE artifact_id=? AND branch='main' ORDER BY seq DESC LIMIT 1`, input.ArtifactID).Scan(&parent)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return databaseError("design.commit.parent", e)
			}
		}
		if e := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0)+1 FROM design_versions WHERE artifact_id=?`, input.ArtifactID).Scan(&seq); e != nil {
			return databaseError(label+".seq", e)
		}
		_, e := tx.ExecContext(ctx, `INSERT INTO design_versions(id,artifact_id,seq,parent_version_id,branch,blob_sha256,size_bytes,kind,author_kind,author_id,session_id,message,provenance_json,created_at)VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, input.ArtifactID, seq, parent, input.Branch, input.BlobSHA256, input.SizeBytes, input.Kind, input.AuthorKind, input.AuthorID, input.SessionID, input.Message, provenance, stamp)
		if e != nil {
			if unique(e) {
				message := " was saved concurrently; reload before saving"
				if side {
					message = " was saved concurrently; retry"
				}
				return core.Error{Kind: core.Conflict, Detail: "design artifact " + input.ArtifactID + message}
			}
			return databaseError(label+".insert", e)
		}
		return nil
	})
	if e != nil {
		return DesignVersion{}, e
	}
	t, e := timestamp(stamp)
	if e != nil {
		return DesignVersion{}, e
	}
	return DesignVersion{ID: id, ArtifactID: input.ArtifactID, Seq: seq, ParentVersionID: parent, Branch: input.Branch, BlobSHA256: input.BlobSHA256, SizeBytes: input.SizeBytes, Kind: input.Kind, AuthorKind: input.AuthorKind, AuthorID: input.AuthorID, SessionID: input.SessionID, Message: input.Message, Provenance: jsonOr(provenance, []byte(`{}`)), CreatedAt: t, AuthorName: s.UserDisplayName(ctx, input.AuthorID)}, nil
}
