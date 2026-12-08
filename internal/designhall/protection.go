package designhall

import (
	"context"
	"database/sql"
	"encoding/json"
)

func stringSet(ids []string) map[string]bool {
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out
}
func (s *Store) ReferencedBlobs(ctx context.Context) (map[string]bool, error) {
	ids, e := s.stringRows(ctx, "design.blob.referenced", `SELECT blob_sha256 FROM design_versions UNION SELECT thumb_blob FROM design_artifacts WHERE thumb_blob IS NOT NULL UNION SELECT json_extract(pin.value,'$.poster_blob') FROM design_publishes p,json_each(p.pinned_set_json) pin WHERE json_extract(pin.value,'$.poster_blob') IS NOT NULL`)
	if e != nil {
		return nil, e
	}
	return stringSet(ids), nil
}
func (s *Store) BlobInUse(ctx context.Context, sha string) (bool, error) {
	var n int64
	e := s.pool.Reader.QueryRowContext(ctx, `SELECT(SELECT COUNT(*) FROM design_versions WHERE blob_sha256=?1)+(SELECT COUNT(*) FROM design_artifacts WHERE thumb_blob=?1)+(SELECT COUNT(*) FROM design_publishes p,json_each(p.pinned_set_json) pin WHERE json_extract(pin.value,'$.poster_blob')=?1)`, sha).Scan(&n)
	if e != nil {
		return false, databaseError("design.blob.in_use", e)
	}
	return n > 0, nil
}
func (s *Store) PublishPinnedIndex(ctx context.Context) (map[string]map[string]bool, error) {
	raw, e := s.stringRows(ctx, "design.version.protected.publishes", `SELECT pinned_set_json FROM design_publishes`)
	if e != nil {
		return nil, e
	}
	out := map[string]map[string]bool{}
	for _, v := range raw {
		parsed := jsonOr(v, nil)
		for _, item := range rawArray(parsed) {
			a, id := rawStringField(item, "artifact_id"), rawStringField(item, "version_id")
			if a != nil && id != nil {
				if out[*a] == nil {
					out[*a] = map[string]bool{}
				}
				out[*a][*id] = true
			}
		}
	}
	return out, nil
}
func (s *Store) ProtectedVersions(ctx context.Context, a DesignArtifact) (map[string]bool, error) {
	pins, e := s.PublishPinnedIndex(ctx)
	if e != nil {
		return nil, e
	}
	return s.ProtectedVersionsWith(ctx, a, pins)
}
func (s *Store) ProtectedVersionsWith(ctx context.Context, a DesignArtifact, pins map[string]map[string]bool) (map[string]bool, error) {
	ids, e := s.stringRows(ctx, "design.version.protected", `SELECT pinned_version_id FROM design_links WHERE pinned_version_id IS NOT NULL AND pinned_version_id IN(SELECT id FROM design_versions WHERE artifact_id=?1) UNION SELECT src_version_id FROM design_links WHERE src_artifact_id=?1 AND src_version_id IS NOT NULL UNION SELECT version_id FROM design_publishes WHERE artifact_id=?1 UNION SELECT version_id FROM design_signals WHERE artifact_id=?1 AND version_id IS NOT NULL`, a.ID)
	if e != nil {
		return nil, e
	}
	out := stringSet(ids)
	if a.HeadVersionID != nil {
		out[*a.HeadVersionID] = true
	}
	if a.ApprovedVersionID != nil {
		out[*a.ApprovedVersionID] = true
	}
	for id := range pins[a.ID] {
		out[id] = true
	}
	return out, nil
}
func (s *Store) VersionInfos(ctx context.Context, id string) ([]VersionInfo, error) {
	rows, e := s.pool.Reader.QueryContext(ctx, `SELECT id,seq,kind,created_at FROM design_versions WHERE artifact_id=?`, id)
	if e != nil {
		return nil, databaseError("design.version.infos", e)
	}
	defer rows.Close()
	out := []VersionInfo{}
	for rows.Next() {
		var v VersionInfo
		var created string
		if e = rows.Scan(&v.ID, &v.Seq, &v.Kind, &created); e != nil {
			return nil, databaseError("design.version.infos", e)
		}
		v.CreatedAt, e = timestamp(created)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, databaseError("design.version.infos", e)
	}
	return out, nil
}
func (s *Store) PruneCandidates(ctx context.Context, cutoff string) ([]string, error) {
	return s.stringRows(ctx, "design.version.prune.candidates", `SELECT artifact_id FROM design_versions WHERE kind='autosave' AND created_at<? GROUP BY artifact_id HAVING COUNT(*)>1`, cutoff)
}
func (s *Store) VersionTotals(ctx context.Context) (int64, int64, error) {
	var n, bytes int64
	e := s.pool.Reader.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(size_bytes),0) FROM design_versions`).Scan(&n, &bytes)
	if e != nil {
		return 0, 0, databaseError("design.version.totals", e)
	}
	return n, bytes, nil
}

const blobUsedSQL = `SELECT EXISTS(SELECT 1 FROM design_versions WHERE blob_sha256=?1) OR EXISTS(SELECT 1 FROM design_artifacts WHERE thumb_blob=?1) OR EXISTS(SELECT 1 FROM design_publishes p,json_each(p.pinned_set_json) pin WHERE json_extract(pin.value,'$.poster_blob')=?1)`

func (s *Store) DeleteVersions(ctx context.Context, ids []string) (PrunedVersions, error) {
	out := PrunedVersions{IDs: []string{}, Blobs: []string{}}
	if len(ids) == 0 {
		return out, nil
	}
	raw, _ := json.Marshal(ids)
	e := s.write(ctx, "design.prune.begin", "design.prune.commit", func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `DELETE FROM design_versions WHERE id IN(SELECT value FROM json_each(?1)) AND kind='autosave'
 AND NOT EXISTS(SELECT 1 FROM design_artifacts a WHERE a.head_version_id=design_versions.id OR a.approved_version_id=design_versions.id)
 AND NOT EXISTS(SELECT 1 FROM design_links l WHERE l.pinned_version_id=design_versions.id OR l.src_version_id=design_versions.id)
 AND NOT EXISTS(SELECT 1 FROM design_signals s WHERE s.version_id=design_versions.id)
 AND NOT EXISTS(SELECT 1 FROM design_publishes p WHERE p.version_id=design_versions.id)
 AND NOT EXISTS(SELECT 1 FROM design_publishes p,json_each(p.pinned_set_json) pin WHERE json_extract(pin.value,'$.version_id')=design_versions.id)
 RETURNING id,blob_sha256,size_bytes`, string(raw))
		if e != nil {
			return databaseError("design.version.prune", e)
		}
		blobs := map[string]int64{}
		for rows.Next() {
			var id, sha string
			var size int64
			if e = rows.Scan(&id, &sha, &size); e != nil {
				rows.Close()
				return databaseError("design.version.prune", e)
			}
			out.IDs = append(out.IDs, id)
			if _, ok := blobs[sha]; !ok {
				blobs[sha] = size
			}
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return databaseError("design.version.prune", e)
		}
		for sha, size := range blobs {
			var used bool
			if e = tx.QueryRowContext(ctx, blobUsedSQL, sha).Scan(&used); e != nil {
				return databaseError("design.prune.blob", e)
			}
			if !used && size > 0 {
				out.ReclaimableBytes += size
			}
			out.Blobs = append(out.Blobs, sha)
		}
		return nil
	})
	if e != nil {
		return PrunedVersions{}, e
	}
	return out, nil
}
func (s *Store) Reclaimable(ctx context.Context, ids []string) (int64, int64, error) {
	if len(ids) == 0 {
		return 0, 0, nil
	}
	raw, _ := json.Marshal(ids)
	var n, bytes int64
	e := s.pool.Reader.QueryRowContext(ctx, `WITH d(id) AS(SELECT value FROM json_each(?1)),b AS(SELECT blob_sha256 AS sha,MAX(size_bytes) AS sz FROM design_versions WHERE id IN(SELECT id FROM d) GROUP BY blob_sha256) SELECT COUNT(*),COALESCE(SUM(sz),0) FROM b WHERE NOT EXISTS(SELECT 1 FROM design_versions v WHERE v.blob_sha256=b.sha AND v.id NOT IN(SELECT id FROM d)) AND NOT EXISTS(SELECT 1 FROM design_artifacts a WHERE a.thumb_blob=b.sha) AND NOT EXISTS(SELECT 1 FROM design_publishes p,json_each(p.pinned_set_json) pin WHERE json_extract(pin.value,'$.poster_blob')=b.sha)`, string(raw)).Scan(&n, &bytes)
	if e != nil {
		return 0, 0, databaseError("design.version.reclaimable", e)
	}
	return n, bytes, nil
}
