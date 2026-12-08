package designhall

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/rustdebug"
)

func (s *Store) artifactRows(ctx context.Context, label, q string, args ...any) ([]DesignArtifact, error) {
	rows, e := s.pool.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, databaseError(label, e)
	}
	defer rows.Close()
	out := []DesignArtifact{}
	for rows.Next() {
		a, e := scanArtifact(rows)
		if e != nil {
			return nil, wrapDB(label, e)
		}
		out = append(out, *a)
	}
	if e = rows.Err(); e != nil {
		return nil, databaseError(label, e)
	}
	return out, nil
}
func (s *Store) FindBySource(ctx context.Context, kind, id string) (*DesignArtifact, error) {
	a, e := scanArtifact(s.pool.Reader.QueryRowContext(ctx, artifactSelect+` WHERE a.source_kind=? AND a.source_id=?`, kind, id))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, wrapDB("design.artifact.by_source", e)
	}
	return a, nil
}
func (s *Store) SourceIndex(ctx context.Context) (map[SourceKey]DesignArtifact, error) {
	rows, e := s.artifactRows(ctx, "design.artifact.source_index", artifactSelect+` WHERE a.source_kind IS NOT NULL`)
	if e != nil {
		return nil, e
	}
	out := map[SourceKey]DesignArtifact{}
	for _, a := range rows {
		if a.SourceKind != nil && a.SourceID != nil {
			out[SourceKey{*a.SourceKind, *a.SourceID}] = a
		}
	}
	return out, nil
}
func (s *Store) ListArtifacts(ctx context.Context, f ArtifactFilter) ([]DesignArtifact, error) {
	if f.Workspaces != nil && len(*f.Workspaces) == 0 {
		return []DesignArtifact{}, nil
	}
	q, args := appendArtifactWhere(f, artifactSelect+` WHERE 1=1`, []any{})
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	if f.Cursor != nil {
		q += ` AND(a.updated_at<? OR(a.updated_at=? AND a.id<?))`
		args = append(args, f.Cursor.Stamp, f.Cursor.Stamp, f.Cursor.ID)
		offset = 0
	}
	q += ` ORDER BY a.updated_at DESC,a.id DESC LIMIT ? OFFSET ?`
	args = append(args, f.EffectiveLimit(), offset)
	return s.artifactRows(ctx, "design.artifact.list", q, args...)
}

func (s *Store) AllArtifactIDs(ctx context.Context) ([]string, error) {
	return s.stringRows(ctx, "design.artifact.all_ids", `SELECT id FROM design_artifacts ORDER BY created_at`)
}
func (s *Store) ArtifactsByIDs(ctx context.Context, ids []string) ([]DesignArtifact, error) {
	if len(ids) == 0 {
		return []DesignArtifact{}, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return s.artifactRows(ctx, "design.artifact.by_ids", artifactSelect+` WHERE a.id IN (`+placeholders(len(ids))+`)`, args...)
}
func (s *Store) StoryIDsFor(ctx context.Context, id string) ([]string, error) {
	return s.stringRows(ctx, "design.links.stories", `SELECT dst_id FROM design_links WHERE src_artifact_id=? AND dst_kind='story' GROUP BY dst_id ORDER BY MIN(created_at),dst_id`, id)
}
func (s *Store) UserDisplayName(ctx context.Context, id string) *string {
	var name nullableTextProjection
	if e := s.pool.Reader.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(display_name,''),username) FROM users WHERE id=?`, id).Scan(&name); e != nil {
		return nil
	}
	return name.value
}
func ArtifactCursor(a DesignArtifact) string { return Stamp(a.UpdatedAt) + "|" + a.ID }
func ParseCursor(raw string) (Cursor, error) {
	bad := func() error {
		return core.Error{Kind: core.Invalid, Detail: "bad cursor " + rustdebug.Quote(raw) + " (expected <updated_at>|<id>)"}
	}
	s := strings.TrimSpace(raw)
	at := strings.LastIndexByte(s, '|')
	if at < 0 || len(s[at+1:]) == 0 || len(s[at+1:]) > 128 {
		return Cursor{}, bad()
	}
	t, e := chronotime.ParseRFC3339(s[:at])
	if e != nil {
		return Cursor{}, bad()
	}
	return Cursor{Stamp(t), s[at+1:]}, nil
}
