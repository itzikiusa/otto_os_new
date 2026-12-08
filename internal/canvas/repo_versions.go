package canvas

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
)

func (r *Repo) Snapshot(ctx context.Context, id, origin string, creator *string, throttle *int64) (*string, error) {
	if throttle != nil {
		delta, err := chronotime.DeltaSeconds(*throttle)
		if err != nil {
			return nil, dbError("canvas version throttle", err)
		}
		cutoff, err := chronotime.Now().CheckedAdd(delta.Neg())
		if err != nil {
			return nil, dbError("canvas version throttle", err)
		}
		var recent string
		err = r.reader.QueryRowContext(ctx, `SELECT id FROM canvas_scene_versions WHERE scene_id=? AND origin=? AND created_at>? LIMIT 1`, id, origin, cutoff.RFC3339()).Scan(&recent)
		if err == nil {
			return nil, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, dbError("canvas version throttle", err)
		}
	}
	var hasFiles bool
	err := r.reader.QueryRowContext(ctx, `SELECT instr(doc_json,'dataURL')>0 FROM canvas_scenes WHERE id=?`, id).Scan(&hasFiles)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, dbError("canvas snapshot probe", err)
	}
	vid, now := core.NewID(), chronotime.Now().RFC3339()
	inserted := false
	if hasFiles {
		inserted, err = r.snapshotExternalized(ctx, id, vid, origin, creator, now)
	} else {
		var res sql.Result
		res, err = r.execute(ctx, "snapshot canvas scene", `INSERT INTO canvas_scene_versions(id,scene_id,doc_json,origin,created_by,created_at,format,size) SELECT ?,s.id,s.doc_json,?,?,?,CASE WHEN json_valid(s.doc_json) THEN json_extract(s.doc_json,'$.format') END,length(s.doc_json) FROM canvas_scenes s WHERE s.id=? AND s.doc_json IS NOT(SELECT v.doc_json FROM canvas_scene_versions v WHERE v.scene_id=s.id ORDER BY v.rowid DESC LIMIT 1)`, vid, origin, creator, now, id)
		if err == nil {
			var n int64
			n, err = res.RowsAffected()
			inserted = n > 0
			err = dbError("snapshot canvas scene", err)
		}
	}
	if err != nil {
		return nil, err
	}
	if !inserted {
		return nil, nil
	}
	if err = r.pruneVersions(ctx, id); err != nil {
		return nil, err
	}
	return &vid, nil
}

var errSnapshotDedup = errors.New("canvas snapshot unchanged")

func (r *Repo) snapshotExternalized(ctx context.Context, id, vid, origin string, creator *string, now string) (bool, error) {
	var doc string
	err := r.reader.QueryRowContext(ctx, `SELECT doc_json FROM canvas_scenes WHERE id=?`, id).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, dbError("canvas snapshot doc", err)
	}
	size := int64(len(doc))
	ext := prepareDoc(doc)
	err = r.withWrite(ctx, "canvas snapshot tx", "canvas snapshot commit", func(tx *sql.Tx) error {
		if err := insertFiles(ctx, tx, ext.Files, now); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO canvas_scene_versions(id,scene_id,doc_json,origin,created_by,created_at,format,size) SELECT ?1,?2,?3,?4,?5,?6,COALESCE(?7,CASE WHEN json_valid(?3) THEN json_extract(?3,'$.format') END),?8 WHERE ?9 IS NOT(SELECT v.doc_json FROM canvas_scene_versions v WHERE v.scene_id=?10 ORDER BY v.rowid DESC LIMIT 1)`, vid, id, ext.Doc, origin, creator, now, ext.Format, size, ext.Doc, id)
		if err != nil {
			return dbError("snapshot canvas scene", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return dbError("snapshot canvas scene", err)
		}
		if n == 0 {
			return errSnapshotDedup
		}
		for _, sha := range ext.Refs {
			if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO canvas_version_files(version_id,sha256) VALUES(?,?)`, vid, sha); err != nil {
				return dbError("insert canvas version file", err)
			}
		}
		return nil
	})
	if errors.Is(err, errSnapshotDedup) {
		return false, nil
	}
	return err == nil, err
}
func (r *Repo) pruneVersions(ctx context.Context, id string) error {
	res, err := r.execute(ctx, "prune canvas version files", `DELETE FROM canvas_version_files WHERE version_id IN(SELECT id FROM canvas_scene_versions WHERE scene_id=? AND rowid NOT IN(SELECT rowid FROM canvas_scene_versions WHERE scene_id=? ORDER BY rowid DESC LIMIT ?))`, id, id, SceneVersionsKept)
	if err != nil {
		return err
	}
	refs, err := res.RowsAffected()
	if err != nil {
		return dbError("prune canvas version files", err)
	}
	if _, err = r.execute(ctx, "prune canvas scene versions", `DELETE FROM canvas_scene_versions WHERE scene_id=? AND rowid NOT IN(SELECT rowid FROM canvas_scene_versions WHERE scene_id=? ORDER BY rowid DESC LIMIT ?)`, id, id, SceneVersionsKept); err != nil {
		return err
	}
	if refs > 0 {
		_, err = r.gcFiles(ctx)
	}
	return err
}
func (r *Repo) ListVersions(ctx context.Context, id string) ([]SceneVersion, error) {
	rows, err := r.reader.QueryContext(ctx, `SELECT id,scene_id,origin,created_by,created_at,COALESCE(size,0),format FROM canvas_scene_versions WHERE scene_id=? ORDER BY rowid DESC`, id)
	if err != nil {
		return nil, dbError("list canvas scene versions", err)
	}
	defer rows.Close()
	out := []SceneVersion{}
	for rows.Next() {
		var v SceneVersion
		var created string
		if err = rows.Scan(&v.ID, &v.SceneID, &v.Origin, &v.CreatedBy, &created, &v.Size, &v.Format); err != nil {
			return nil, dbError("list canvas scene versions", err)
		}
		v.CreatedAt, err = timestamp(created)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, dbError("list canvas scene versions", rows.Err())
}
func (r *Repo) VersionDoc(ctx context.Context, scene, version string) (*string, error) {
	var doc string
	err := r.reader.QueryRowContext(ctx, `SELECT doc_json FROM canvas_scene_versions WHERE scene_id=? AND id=?`, scene, version).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, dbError("get canvas scene version", err)
	}
	if !strings.Contains(doc, FileRefPrefix) {
		return &doc, nil
	}
	files, err := readFileContents(ctx, r.reader, "get canvas version files", `SELECT f.sha256,f.data_url FROM canvas_version_files r JOIN canvas_files f ON f.sha256=r.sha256 WHERE r.version_id=?`, version)
	if err != nil {
		return nil, err
	}
	out := rehydrateFiles(doc, files)
	return &out, nil
}
