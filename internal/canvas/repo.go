package canvas

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
)

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Repo borrows the lifecycle-owned Store. Scene documents and images live in
// SQLite; this DAO never discovers a profile, touches scratch files or owns IO
// goroutines. Metadata reads intentionally do not fetch opaque documents.
type Repo struct {
	store  *state.Store
	reader queryer
}

func (r *Repo) withWrite(ctx context.Context, begin, commit string, fn func(*sql.Tx) error) error {
	entered := false
	var callbackErr error
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error { entered = true; callbackErr = fn(tx); return callbackErr })
	if callbackErr != nil {
		return callbackErr
	}
	if err == nil {
		return nil
	}
	if entered {
		return dbError(commit, err)
	}
	return dbError(begin, err)
}
func NewRepo(store *state.Store) *Repo { return &Repo{store: store, reader: store.Reader} }
func dbError(label string, err error) error {
	if err == nil {
		return nil
	}
	var typed core.Error
	if errors.As(err, &typed) {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + err.Error()}
}
func absent(id string) error { return core.Error{Kind: core.NotFound, Detail: "canvas scene " + id} }
func timestamp(raw string) (chronotime.Time, error) {
	t, err := chronotime.ParseRFC3339(raw)
	if err != nil {
		return t, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", raw, err)}
	}
	return t, nil
}

type scanner interface{ Scan(...any) error }

const sceneColumns = `id,workspace_id,story_id,title,doc_json,thumbnail,provider,section,session_id,created_by,created_at,updated_at`
const summaryColumns = `id,workspace_id,story_id,title,thumbnail,section,format,created_at,updated_at`

func scanScene(row scanner) (Scene, error) {
	var s Scene
	var created, updated string
	err := row.Scan(&s.ID, &s.WorkspaceID, &s.StoryID, &s.Title, &s.DocJSON, &s.Thumbnail, &s.Provider, &s.Section, &s.SessionID, &s.CreatedBy, &created, &updated)
	if err != nil {
		return s, err
	}
	s.CreatedAt, err = timestamp(created)
	if err != nil {
		return Scene{}, err
	}
	s.UpdatedAt, err = timestamp(updated)
	return s, err
}
func scanSummary(row scanner) (SceneSummary, error) {
	var s SceneSummary
	var created, updated string
	err := row.Scan(&s.ID, &s.WorkspaceID, &s.StoryID, &s.Title, &s.Thumbnail, &s.Section, &s.Format, &created, &updated)
	if err != nil {
		return s, err
	}
	s.CreatedAt, err = timestamp(created)
	if err != nil {
		return SceneSummary{}, err
	}
	s.UpdatedAt, err = timestamp(updated)
	return s, err
}
func (r *Repo) Create(ctx context.Context, in NewScene) (Scene, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	prep := prepareDoc(in.DocJSON)
	err := r.withWrite(ctx, "create canvas scene tx", "create canvas scene commit", func(tx *sql.Tx) error {
		if err := insertFiles(ctx, tx, prep.Files, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO canvas_scenes(id,workspace_id,story_id,title,doc_json,thumbnail,provider,section,created_by,created_at,updated_at) VALUES(?,?,?,?,?,NULL,?,?,?,?,?)`, id, in.WorkspaceID, in.StoryID, in.Title, prep.Doc, in.Provider, in.Section, in.CreatedBy, now, now); err != nil {
			return dbError("create canvas scene", err)
		}
		_, err := syncSceneRefs(ctx, tx, id, prep.Refs)
		return err
	})
	if err != nil {
		return Scene{}, dbError("create canvas scene tx", err)
	}
	return r.required(ctx, id)
}
func (r *Repo) required(ctx context.Context, id string) (Scene, error) {
	s, err := r.Get(ctx, id)
	if err != nil {
		return Scene{}, err
	}
	if s == nil {
		return Scene{}, absent(id)
	}
	return *s, nil
}
func (r *Repo) Get(ctx context.Context, id string) (*Scene, error) {
	s, err := scanScene(r.reader.QueryRowContext(ctx, `SELECT `+sceneColumns+` FROM canvas_scenes WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, dbError("get canvas scene", err)
	}
	return &s, nil
}
func (r *Repo) list(ctx context.Context, label, q string, args ...any) ([]SceneSummary, error) {
	rows, err := r.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, dbError(label, err)
	}
	defer rows.Close()
	out := []SceneSummary{}
	for rows.Next() {
		s, err := scanSummary(rows)
		if err != nil {
			return nil, dbError(label, err)
		}
		out = append(out, s)
	}
	return out, dbError(label, rows.Err())
}
func (r *Repo) ListForWorkspace(ctx context.Context, ws string) ([]SceneSummary, error) {
	return r.list(ctx, "list canvas scenes for workspace", `SELECT `+summaryColumns+` FROM canvas_scenes WHERE workspace_id=? ORDER BY updated_at DESC`, ws)
}
func (r *Repo) ListForStory(ctx context.Context, story string) ([]SceneSummary, error) {
	return r.list(ctx, "list canvas scenes for story", `SELECT `+summaryColumns+` FROM canvas_scenes WHERE story_id=? ORDER BY updated_at DESC`, story)
}
func (r *Repo) ListForUser(ctx context.Context, user string) ([]SceneSummary, error) {
	return r.list(ctx, "list canvas scenes for user", `SELECT `+summaryColumns+` FROM canvas_scenes WHERE created_by=? ORDER BY updated_at DESC`, user)
}
func (r *Repo) WorkspaceOf(ctx context.Context, id string) (*string, error) {
	var ws string
	err := r.reader.QueryRowContext(ctx, `SELECT workspace_id FROM canvas_scenes WHERE id=?`, id).Scan(&ws)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, dbError("canvas scene workspace", err)
	}
	return &ws, nil
}
func (r *Repo) Summary(ctx context.Context, id string) (SceneSummary, error) {
	s, err := scanSummary(r.reader.QueryRowContext(ctx, `SELECT `+summaryColumns+` FROM canvas_scenes WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return SceneSummary{}, absent(id)
	}
	return s, dbError("get canvas scene summary", err)
}
func (r *Repo) Update(ctx context.Context, id string, patch SceneUpdate) (Scene, error) {
	if err := r.applyUpdate(ctx, id, patch); err != nil {
		return Scene{}, err
	}
	return r.required(ctx, id)
}
func (r *Repo) UpdateSummary(ctx context.Context, id string, patch SceneUpdate) (SceneSummary, error) {
	if err := r.applyUpdate(ctx, id, patch); err != nil {
		return SceneSummary{}, err
	}
	return r.Summary(ctx, id)
}

var errUnchangedOrAbsent = errors.New("canvas update matched no row")

func (r *Repo) applyUpdate(ctx context.Context, id string, patch SceneUpdate) error {
	now := chronotime.Now().RFC3339()
	var prep *externalizedDocument
	var doc any
	if patch.DocJSON != nil {
		v := prepareDoc(*patch.DocJSON)
		prep = &v
		doc = v.Doc
	}
	var stamp any
	if patch.ExpectUpdatedAt != nil {
		stamp = patch.ExpectUpdatedAt.RFC3339()
	}
	var dropped int64
	err := r.withWrite(ctx, "update canvas scene tx", "update canvas scene commit", func(tx *sql.Tx) error {
		if prep != nil {
			if err := insertFiles(ctx, tx, prep.Files, now); err != nil {
				return err
			}
		}
		result, err := tx.ExecContext(ctx, `UPDATE canvas_scenes SET title=COALESCE(?,title),doc_json=COALESCE(?,doc_json),thumbnail=COALESCE(?,thumbnail),provider=COALESCE(?,provider),section=COALESCE(?,section),story_id=COALESCE(?,story_id),updated_at=? WHERE id=? AND (? IS NULL OR updated_at=?)`, patch.Title, doc, patch.Thumbnail, patch.Provider, patch.Section, patch.StoryID, now, id, stamp, stamp)
		if err != nil {
			return dbError("update canvas scene", err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return dbError("update canvas scene", err)
		}
		if n == 0 {
			return errUnchangedOrAbsent
		}
		if prep != nil {
			dropped, err = syncSceneRefs(ctx, tx, id, prep.Refs)
		}
		return err
	})
	if errors.Is(err, errUnchangedOrAbsent) {
		ws, e := r.WorkspaceOf(ctx, id)
		if e != nil {
			return e
		}
		if ws == nil {
			return absent(id)
		}
		return core.Error{Kind: core.Conflict, Detail: "canvas scene " + id + " changed since the edit began"}
	}
	if err != nil {
		return dbError("update canvas scene tx", err)
	}
	if dropped > 0 {
		_, err = r.gcFiles(ctx)
	}
	return err
}
func (r *Repo) Delete(ctx context.Context, id string) error {
	var refs, live int64
	err := r.withWrite(ctx, "delete canvas scene begin", "delete canvas scene commit", func(tx *sql.Tx) error {
		steps := []struct {
			label, q string
			count    *int64
		}{
			{"delete canvas scene refs", `DELETE FROM canvas_scene_refs WHERE scene_id=?`, nil},
			{"delete canvas version files", `DELETE FROM canvas_version_files WHERE version_id IN(SELECT id FROM canvas_scene_versions WHERE scene_id=?)`, &refs},
			{"delete canvas scene versions", `DELETE FROM canvas_scene_versions WHERE scene_id=?`, nil},
			{"delete canvas scene files", `DELETE FROM canvas_scene_files WHERE scene_id=?`, &live},
		}
		for _, step := range steps {
			res, err := tx.ExecContext(ctx, step.q, id)
			if err != nil {
				return dbError(step.label, err)
			}
			if step.count != nil {
				n, e := res.RowsAffected()
				if e != nil {
					return dbError(step.label, e)
				}
				*step.count = n
			}
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM canvas_scenes WHERE id=?`, id)
		if err != nil {
			return dbError("delete canvas scene", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return dbError("delete canvas scene", err)
		}
		if n == 0 {
			return absent(id)
		}
		return nil
	})
	if err != nil {
		return dbError("delete canvas scene begin", err)
	}
	if refs+live > 0 {
		_, err = r.gcFiles(ctx)
	}
	return err
}
func (r *Repo) SetSession(ctx context.Context, id, session string) error {
	var n int64
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE canvas_scenes SET session_id=?,updated_at=? WHERE id=?`, session, chronotime.Now().RFC3339(), id)
		if e != nil {
			return e
		}
		n, e = res.RowsAffected()
		return e
	})
	if err != nil {
		return dbError("set canvas scene session", err)
	}
	if n == 0 {
		return absent(id)
	}
	return nil
}
