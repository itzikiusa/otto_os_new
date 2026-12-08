package designhall

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"otto/internal/core"
)

const MaxBulkLinks = 10000
const linkSelect = `SELECT id,src_artifact_id,src_version_id,src_node,dst_kind,dst_id,dst_node,rel,policy,pinned_version_id,origin,broken,meta_json,created_by,created_at FROM design_links`

func scanLink(row rowScanner) (*DesignLink, error) {
	var l DesignLink
	var src, dst, meta, created string
	var broken int64
	e := row.Scan(&l.ID, &l.SrcArtifactID, &l.SrcVersionID, &src, &l.DstKind, &l.DstID, &dst, &l.Rel, &l.Policy, &l.PinnedVersionID, &l.Origin, &broken, &meta, &l.CreatedBy, &created)
	if e != nil {
		return nil, e
	}
	if src != "" {
		l.SrcNode = &src
	}
	if dst != "" {
		l.DstNode = &dst
	}
	l.Broken = broken != 0
	l.Meta = jsonOr(meta, []byte(`{}`))
	l.CreatedAt, e = timestamp(created)
	if e != nil {
		return nil, e
	}
	return &l, nil
}
func requireVersionOn(ctx context.Context, tx *sql.Tx, artifact, version string) error {
	var present bool
	e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM design_versions WHERE id=? AND artifact_id=?)`, version, artifact).Scan(&present)
	if e != nil {
		return databaseError("design.reference.version", e)
	}
	if !present {
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("version %s of %s no longer exists; reload", version, artifact)}
	}
	return nil
}
func checkLinkVersions(ctx context.Context, tx *sql.Tx, l NewLink) error {
	if l.SrcVersionID != nil {
		if e := requireVersionOn(ctx, tx, l.SrcArtifactID, *l.SrcVersionID); e != nil {
			return e
		}
	}
	if !l.Broken && l.DstKind == "artifact" && l.PinnedVersionID != nil {
		return requireVersionOn(ctx, tx, l.DstID, *l.PinnedVersionID)
	}
	return nil
}
func insertLinkOn(ctx context.Context, tx *sql.Tx, id, origin string, l NewLink, ignore bool) error {
	meta, e := valueString(l.Meta)
	if e != nil {
		return e
	}
	verb := "INSERT"
	if ignore {
		verb += " OR IGNORE"
	}
	_, e = tx.ExecContext(ctx, verb+` INTO design_links(id,src_artifact_id,src_version_id,src_node,dst_kind,dst_id,dst_node,rel,policy,pinned_version_id,origin,broken,meta_json,created_by,created_at)VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, l.SrcArtifactID, l.SrcVersionID, l.SrcNode, l.DstKind, l.DstID, l.DstNode, l.Rel, l.Policy, l.PinnedVersionID, origin, l.Broken, meta, l.CreatedBy, nowStamp())
	return e
}
func (s *Store) InsertLink(ctx context.Context, l NewLink) (DesignLink, error) {
	id := core.NewID()
	e := s.write(ctx, "design.link.begin", "design.link.commit", func(tx *sql.Tx) error {
		if e := checkLinkVersions(ctx, tx, l); e != nil {
			return e
		}
		if e := insertLinkOn(ctx, tx, id, l.Origin, l, false); e != nil {
			if unique(e) {
				return core.Error{Kind: core.Conflict, Detail: "that link already exists"}
			}
			return wrapDB("design.link.insert", e)
		}
		return nil
	})
	if e != nil {
		return DesignLink{}, e
	}
	out, e := s.GetLink(ctx, id)
	if e != nil {
		return DesignLink{}, e
	}
	if out == nil {
		return DesignLink{}, core.Error{Kind: core.NotFound, Detail: "design link " + id}
	}
	return *out, nil
}
func (s *Store) GetLink(ctx context.Context, id string) (*DesignLink, error) {
	l, e := scanLink(s.pool.Reader.QueryRowContext(ctx, linkSelect+` WHERE id=?`, id))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, wrapDB("design.link.get", e)
	}
	return l, nil
}
func (s *Store) DeleteLink(ctx context.Context, id string) error {
	r, e := s.pool.Writer.ExecContext(ctx, `DELETE FROM design_links WHERE id=?`, id)
	if e != nil {
		return databaseError("design.link.delete", e)
	}
	n, e := r.RowsAffected()
	if e != nil {
		return databaseError("design.link.delete", e)
	}
	if n == 0 {
		return core.Error{Kind: core.NotFound, Detail: "design link " + id}
	}
	return nil
}

type linkKey struct{ rel, kind, id, src, dst string }

func (s *Store) ReplaceExtracted(ctx context.Context, src string, links []NewLink) (bool, error) {
	old := map[linkKey]bool{}
	next := map[linkKey]bool{}
	for _, l := range links {
		next[linkKey{l.Rel, l.DstKind, l.DstID, l.SrcNode, l.DstNode}] = true
	}
	e := s.write(ctx, "design.links.replace.begin", "design.links.replace.commit", func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `DELETE FROM design_links WHERE src_artifact_id=? AND origin='extracted' RETURNING rel,dst_kind,dst_id,src_node,dst_node`, src)
		if e != nil {
			return databaseError("design.links.replace.delete", e)
		}
		for rows.Next() {
			var k linkKey
			if e = rows.Scan(&k.rel, &k.kind, &k.id, &k.src, &k.dst); e != nil {
				rows.Close()
				return databaseError("design.links.replace.delete", e)
			}
			old[k] = true
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return databaseError("design.links.replace.delete", e)
		}
		for _, l := range links {
			if e = checkLinkVersions(ctx, tx, l); e != nil {
				return e
			}
			if e = insertLinkOn(ctx, tx, core.NewID(), "extracted", l, true); e != nil {
				return wrapDB("design.links.replace.insert", e)
			}
		}
		return nil
	})
	if e != nil {
		return false, e
	}
	if len(old) != len(next) {
		return true, nil
	}
	for k := range old {
		if !next[k] {
			return true, nil
		}
	}
	return false, nil
}
func (s *Store) linkRows(ctx context.Context, label, q string, args ...any) ([]DesignLink, error) {
	rows, e := s.pool.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, databaseError(label, e)
	}
	defer rows.Close()
	out := []DesignLink{}
	for rows.Next() {
		l, e := scanLink(rows)
		if e != nil {
			return nil, wrapDB(label, e)
		}
		out = append(out, *l)
	}
	if e = rows.Err(); e != nil {
		return nil, databaseError(label, e)
	}
	return out, nil
}
func (s *Store) LinksOut(ctx context.Context, id string) ([]DesignLink, error) {
	return s.linkRows(ctx, "design.links.out", linkSelect+` WHERE src_artifact_id=? ORDER BY rel,created_at`, id)
}
func (s *Store) LinksIn(ctx context.Context, id string) ([]DesignLink, error) {
	return s.linkRows(ctx, "design.links.in", linkSelect+` WHERE dst_kind='artifact' AND dst_id=? ORDER BY rel,created_at`, id)
}
func (s *Store) LinksTouching(ctx context.Context, ids []string, out, in bool) ([]DesignLink, error) {
	if len(ids) == 0 || !(out || in) {
		return []DesignLink{}, nil
	}
	p := placeholders(len(ids))
	conditions := []string{}
	args := []any{}
	if out {
		conditions = append(conditions, `src_artifact_id IN (`+p+`)`)
		for _, id := range ids {
			args = append(args, id)
		}
	}
	if in {
		conditions = append(conditions, `(dst_kind='artifact' AND dst_id IN (`+p+`))`)
		for _, id := range ids {
			args = append(args, id)
		}
	}
	return s.linkRows(ctx, "design.links.bulk", linkSelect+` WHERE `+strings.Join(conditions, " OR ")+` ORDER BY src_artifact_id,rel,created_at LIMIT 10000`, args...)
}
func (s *Store) LinkCounts(ctx context.Context, id string) (int64, int64, error) {
	var out, in int64
	e := s.pool.Reader.QueryRowContext(ctx, `SELECT(SELECT COUNT(*) FROM design_links WHERE src_artifact_id=?1),(SELECT COUNT(*) FROM design_links WHERE dst_kind='artifact' AND dst_id=?1)`, id).Scan(&out, &in)
	if e != nil {
		return 0, 0, databaseError("design.links.count", e)
	}
	return out, in, nil
}
func (s *Store) RenderAdjacency(ctx context.Context, start []string, max uint64) (Adjacency, error) {
	adj := Adjacency{}
	seen := map[string]bool{}
	for _, id := range start {
		seen[id] = true
	}
	tooLarge := func() error {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("render graph exceeds the %d-artifact validation limit", max)}
	}
	if uint64(len(seen)) > max {
		return nil, tooLarge()
	}
	frontier := []string{}
	for id := range seen {
		frontier = append(frontier, id)
	}
	for len(frontier) > 0 {
		args := []any{"embeds", "uses_component", "uses_tokens"}
		for _, id := range frontier {
			args = append(args, id)
		}
		rows, e := s.pool.Reader.QueryContext(ctx, `SELECT DISTINCT src_artifact_id,dst_id FROM design_links WHERE dst_kind='artifact' AND rel IN(?,?,?) AND src_artifact_id IN(`+placeholders(len(frontier))+`)`, args...)
		if e != nil {
			return nil, databaseError("design.links.adjacency", e)
		}
		next := []string{}
		for rows.Next() {
			var src, dst string
			if e = rows.Scan(&src, &dst); e != nil {
				rows.Close()
				return nil, databaseError("design.links.adjacency", e)
			}
			adj[src] = append(adj[src], dst)
			if !seen[dst] {
				seen[dst] = true
				if uint64(len(seen)) > max {
					rows.Close()
					return nil, tooLarge()
				}
				next = append(next, dst)
			}
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, databaseError("design.links.adjacency", e)
		}
		frontier = next
	}
	return adj, nil
}
func (s *Store) ReferenceCount(ctx context.Context, id string) (int64, error) {
	var n int64
	e := s.pool.Reader.QueryRowContext(ctx, `SELECT COUNT(DISTINCT src_artifact_id) FROM design_links WHERE dst_kind='artifact' AND dst_id=?1 AND src_artifact_id!=?1`, id).Scan(&n)
	if e != nil {
		return 0, databaseError("design.links.refcount", e)
	}
	return n, nil
}
func (s *Store) ReferenceCounts(ctx context.Context, ids []string) (map[string]int64, error) {
	out := map[string]int64{}
	for from := 0; from < len(ids); from += 500 {
		to := from + 500
		if to > len(ids) {
			to = len(ids)
		}
		args := []any{}
		for _, id := range ids[from:to] {
			args = append(args, id)
		}
		rows, e := s.pool.Reader.QueryContext(ctx, `SELECT dst_id,COUNT(DISTINCT src_artifact_id) FROM design_links WHERE dst_kind='artifact' AND dst_id IN(`+placeholders(to-from)+`) AND src_artifact_id!=dst_id GROUP BY dst_id`, args...)
		if e != nil {
			return nil, databaseError("design.links.refcounts", e)
		}
		for rows.Next() {
			var id string
			var n int64
			if e = rows.Scan(&id, &n); e != nil {
				rows.Close()
				return nil, databaseError("design.links.refcounts", e)
			}
			out[id] = n
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, databaseError("design.links.refcounts", e)
		}
	}
	return out, nil
}
func (s *Store) DeleteArtifact(ctx context.Context, id string) ([]string, error) {
	blobs := map[string]bool{}
	e := s.write(ctx, "design.artifact.delete.begin", "design.artifact.delete.commit", func(tx *sql.Tx) error {
		var thumb *string
		e := tx.QueryRowContext(ctx, `DELETE FROM design_artifacts WHERE id=? RETURNING thumb_blob`, id).Scan(&thumb)
		if errors.Is(e, sql.ErrNoRows) {
			return core.Error{Kind: core.NotFound, Detail: "design artifact " + id}
		}
		if e != nil {
			return databaseError("design.artifact.delete", e)
		}
		if thumb != nil {
			blobs[*thumb] = true
		}
		rows, e := tx.QueryContext(ctx, `DELETE FROM design_versions WHERE artifact_id=? RETURNING blob_sha256`, id)
		if e != nil {
			return databaseError("design.artifact.delete.versions", e)
		}
		for rows.Next() {
			var sha string
			if e = rows.Scan(&sha); e != nil {
				rows.Close()
				return databaseError("design.artifact.delete.versions", e)
			}
			blobs[sha] = true
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return databaseError("design.artifact.delete.versions", e)
		}
		if _, e = tx.ExecContext(ctx, `DELETE FROM design_links WHERE src_artifact_id=?`, id); e != nil {
			return databaseError("design.artifact.delete.links", e)
		}
		if _, e = tx.ExecContext(ctx, `UPDATE design_links SET broken=1 WHERE dst_kind='artifact' AND dst_id=?`, id); e != nil {
			return databaseError("design.artifact.delete.backlinks", e)
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	s.FTSRemove(ctx, id)
	out := []string{}
	for sha := range blobs {
		out = append(out, sha)
	}
	sort.Strings(out)
	return out, nil
}
