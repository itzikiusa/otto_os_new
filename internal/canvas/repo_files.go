package canvas

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"strings"
)

func prepareDoc(doc string) externalizedDocument {
	if !hasInlineFiles(doc) {
		return externalizedDocument{Doc: doc, Files: []externalFile{}, Refs: scanRefs(doc)}
	}
	return externalizeFiles(doc)
}
func insertFiles(ctx context.Context, tx *sql.Tx, files []externalFile, now string) error {
	for _, f := range files {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO canvas_files(sha256,mime,data_url,size,created_at) VALUES(?,?,?,?,?)`, f.SHA256, f.MIME, f.DataURL, int64(len(f.DataURL)), now); err != nil {
			return dbError("insert canvas file", err)
		}
	}
	return nil
}
func syncSceneRefs(ctx context.Context, tx *sql.Tx, id string, refs []string) (int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT sha256 FROM canvas_scene_files WHERE scene_id=? ORDER BY sha256`, id)
	if err != nil {
		return 0, dbError("canvas scene files", err)
	}
	have := []string{}
	for rows.Next() {
		var sha string
		if err = rows.Scan(&sha); err != nil {
			_ = rows.Close()
			return 0, dbError("canvas scene files", err)
		}
		have = append(have, sha)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return 0, dbError("canvas scene files", err)
	}
	equal := len(have) == len(refs)
	if equal {
		for i := range refs {
			if refs[i] != have[i] {
				equal = false
				break
			}
		}
	}
	if equal {
		return 0, nil
	}
	want := map[string]bool{}
	for _, sha := range refs {
		want[sha] = true
	}
	var dropped int64
	for _, sha := range have {
		if !want[sha] {
			res, err := tx.ExecContext(ctx, `DELETE FROM canvas_scene_files WHERE scene_id=? AND sha256=?`, id, sha)
			if err != nil {
				return 0, dbError("drop canvas scene file", err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return 0, dbError("drop canvas scene file", err)
			}
			dropped += n
		}
	}
	for _, sha := range refs {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO canvas_scene_files(scene_id,sha256) VALUES(?,?)`, id, sha); err != nil {
			return 0, dbError("add canvas scene file", err)
		}
	}
	return dropped, nil
}
func (r *Repo) execute(ctx context.Context, label, q string, args ...any) (sql.Result, error) {
	var result sql.Result
	err := r.withWrite(ctx, label, label, func(tx *sql.Tx) error {
		var e error
		result, e = tx.ExecContext(ctx, q, args...)
		return dbError(label, e)
	})
	return result, err
}
func (r *Repo) gcFiles(ctx context.Context) (int64, error) {
	result, err := r.execute(ctx, "gc canvas files", `DELETE FROM canvas_files WHERE NOT EXISTS(SELECT 1 FROM canvas_version_files r WHERE r.sha256=canvas_files.sha256) AND NOT EXISTS(SELECT 1 FROM canvas_scene_files l WHERE l.sha256=canvas_files.sha256)`)
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	return n, dbError("gc canvas files", err)
}
func (r *Repo) FileStoreStats(ctx context.Context) (FileStats, error) {
	var s FileStats
	err := r.reader.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(size),0) FROM canvas_files`).Scan(&s.Count, &s.Bytes)
	return s, dbError("canvas file stats", err)
}
func readFileContents(ctx context.Context, q queryer, label, query string, args ...any) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, dbError(label, err)
	}
	defer rows.Close()
	files := map[string]string{}
	for rows.Next() {
		var sha, data string
		if err = rows.Scan(&sha, &data); err != nil {
			return nil, dbError(label, err)
		}
		files[sha] = data
	}
	return files, dbError(label, rows.Err())
}
func (r *Repo) RehydrateLive(ctx context.Context, scene Scene) (Scene, error) {
	if !strings.Contains(scene.DocJSON, FileRefPrefix) {
		return scene, nil
	}
	files, err := readFileContents(ctx, r.reader, "get canvas scene files", `SELECT f.sha256,f.data_url FROM canvas_scene_files r JOIN canvas_files f ON f.sha256=r.sha256 WHERE r.scene_id=?`, scene.ID)
	if err != nil {
		return Scene{}, err
	}
	scene.DocJSON = rehydrateFiles(scene.DocJSON, files)
	return scene, nil
}
func (r *Repo) FileWithWorkspaces(ctx context.Context, sha string) (*FileWithWorkspaces, error) {
	var f FileWithWorkspaces
	err := r.reader.QueryRowContext(ctx, `SELECT mime,data_url FROM canvas_files WHERE sha256=?`, sha).Scan(&f.MIME, &f.DataURL)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, dbError("get canvas file", err)
	}
	rows, err := r.reader.QueryContext(ctx, `SELECT DISTINCT s.workspace_id FROM canvas_scenes s WHERE s.id IN(SELECT scene_id FROM canvas_scene_files WHERE sha256=?1) OR s.id IN(SELECT v.scene_id FROM canvas_scene_versions v JOIN canvas_version_files r ON r.version_id=v.id WHERE r.sha256=?1)`, sha)
	if err != nil {
		return nil, dbError("canvas file workspaces", err)
	}
	defer rows.Close()
	f.Workspaces = []string{}
	for rows.Next() {
		var ws string
		if err = rows.Scan(&ws); err != nil {
			return nil, dbError("canvas file workspaces", err)
		}
		f.Workspaces = append(f.Workspaces, ws)
	}
	return &f, dbError("canvas file workspaces", rows.Err())
}

var errReadComplete = errors.New("canvas read complete; rollback source read transaction")

func (r *Repo) PortableScene(ctx context.Context, id string) (*Scene, error) {
	var scene *Scene
	var files map[string]string
	err := r.withWrite(ctx, "portable canvas begin", "portable canvas commit", func(tx *sql.Tx) error {
		s, err := scanScene(tx.QueryRowContext(ctx, `SELECT `+sceneColumns+` FROM canvas_scenes WHERE id=?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return errReadComplete
		}
		if err != nil {
			return dbError("portable canvas scene", err)
		}
		scene = &s
		refs := scanRefs(s.DocJSON)
		if len(refs) == 0 {
			return errReadComplete
		}
		raw, err := json.Marshal(refs)
		if err != nil {
			return err
		}
		files, err = readFileContents(ctx, tx, "portable canvas images", `SELECT sha256,data_url FROM canvas_files WHERE sha256 IN(SELECT value FROM json_each(?))`, string(raw))
		if err != nil {
			return err
		}
		if len(files) != len(refs) {
			return core.Error{Kind: core.NotFound, Detail: "a Canvas image is missing; cannot create a portable copy"}
		}
		return nil
	})
	if errors.Is(err, errReadComplete) {
		return scene, nil
	}
	if err != nil {
		return nil, err
	}
	scene.DocJSON = rehydrateFiles(scene.DocJSON, files)
	return scene, nil
}
