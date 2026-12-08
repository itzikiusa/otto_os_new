package productrepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
)

type ProductStoryVersion struct {
	ID          string          `json:"id"`
	StoryID     string          `json:"story_id"`
	VersionNo   int64           `json:"version_no"`
	Kind        string          `json:"kind"`
	Title       string          `json:"title"`
	BodyMD      string          `json:"body_md"`
	RawJSON     *string         `json:"raw_json"`
	ChangeNotes *string         `json:"change_notes"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   chronotime.Time `json:"created_at"`
}
type NewVersion struct {
	StoryID, Kind, Title, BodyMD string
	RawJSON, ChangeNotes         *string
	CreatedBy                    string
}
type SwarmStoryLink struct {
	ProjectID   string `json:"project_id"`
	SwarmID     string `json:"swarm_id"`
	ProjectName string `json:"project_name"`
}

const versionColumns = `id,story_id,version_no,kind,title,body_md,raw_json,change_notes,created_by,created_at`

func scanVersion(row rowScanner, label string) (v ProductStoryVersion, err error) {
	var created string
	err = row.Scan(&v.ID, &v.StoryID, &v.VersionNo, &v.Kind, &v.Title, &v.BodyMD, &v.RawJSON, &v.ChangeNotes, &v.CreatedBy, &created)
	if err != nil {
		return v, dbError(label, err)
	}
	v.CreatedAt, err = timestamp(created)
	return
}
func (r *Repository) AddVersion(ctx context.Context, v NewVersion) (out ProductStoryVersion, err error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	label := "add version begin"
	err = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var next int64
		label = "compute version_no"
		if e := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version_no),0)+1 FROM product_story_versions WHERE story_id=?`, v.StoryID).Scan(&next); e != nil {
			return e
		}
		label = "add version"
		if _, e := tx.ExecContext(ctx, `INSERT INTO product_story_versions(id,story_id,version_no,kind,title,body_md,raw_json,change_notes,created_by,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, id, v.StoryID, next, v.Kind, v.Title, v.BodyMD, v.RawJSON, v.ChangeNotes, v.CreatedBy, now); e != nil {
			return e
		}
		var e error
		out, e = scanVersion(tx.QueryRowContext(ctx, `SELECT `+versionColumns+` FROM product_story_versions WHERE id=?`, id), "added version")
		if e != nil {
			return e
		}
		label = "add version commit"
		return nil
	})
	if err != nil {
		var ce core.Error
		if !errors.As(err, &ce) {
			err = dbError(label, err)
		}
	}
	return
}
func (r *Repository) GetVersion(ctx context.Context, id string) (ProductStoryVersion, error) {
	return scanVersion(r.store.Reader.QueryRowContext(ctx, `SELECT `+versionColumns+` FROM product_story_versions WHERE id=?`, id), "get version")
}
func (r *Repository) ListVersions(ctx context.Context, story string) ([]ProductStoryVersion, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT id,story_id,version_no,kind,title,'' AS body_md,raw_json,change_notes,created_by,created_at FROM product_revision_summaries WHERE story_id=? ORDER BY version_no DESC`, story)
	if e != nil {
		return nil, dbError("list versions", e)
	}
	defer rows.Close()
	out := []ProductStoryVersion{}
	for rows.Next() {
		v, e := scanVersion(rows, "list versions")
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("list versions", e)
	}
	return out, nil
}
func (r *Repository) CountVersions(ctx context.Context, story string) (int64, error) {
	var n int64
	e := r.store.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM product_story_versions WHERE story_id=?`, story).Scan(&n)
	if e != nil {
		return 0, dbError("count versions", e)
	}
	return n, nil
}
func (r *Repository) SyncedPageVersion(ctx context.Context, story string) (*int64, error) {
	var n *int64
	e := r.store.Reader.QueryRowContext(ctx, `SELECT CASE WHEN json_valid(raw_json) THEN CAST(json_extract(raw_json,'$.version') AS INTEGER) END FROM product_story_versions WHERE story_id=? AND kind IN('source','published') ORDER BY version_no DESC LIMIT 1`, story).Scan(&n)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("synced page version", e)
	}
	return n, nil
}
func (r *Repository) optionalVersion(ctx context.Context, label, query string, args ...any) (*ProductStoryVersion, error) {
	v, e := scanVersion(r.store.Reader.QueryRowContext(ctx, query, args...), label)
	if e != nil {
		var c core.Error
		if errors.As(e, &c) && c.Kind == core.NotFound {
			return nil, nil
		}
		return nil, e
	}
	return &v, nil
}
func (r *Repository) LatestSourceVersion(ctx context.Context, story string) (*ProductStoryVersion, error) {
	return r.optionalVersion(ctx, "latest source version", `SELECT s.id,s.story_id,s.version_no,s.kind,s.title,v.body_md,s.raw_json,s.change_notes,s.created_by,s.created_at FROM product_revision_summaries s JOIN product_story_versions v ON v.id=s.id WHERE s.story_id=? AND s.kind='source' ORDER BY s.version_no DESC LIMIT 1`, story)
}
func (r *Repository) LatestPlanVersion(ctx context.Context, story string) (*ProductStoryVersion, error) {
	return r.optionalVersion(ctx, "latest plan version", `SELECT `+versionColumns+` FROM product_story_versions WHERE story_id=? AND kind='plan' ORDER BY version_no DESC LIMIT 1`, story)
}
func (r *Repository) LatestVersionOfKind(ctx context.Context, story, kind string) (*ProductStoryVersion, error) {
	return r.optionalVersion(ctx, "latest version of kind", `SELECT `+versionColumns+` FROM product_story_versions WHERE story_id=? AND kind=? ORDER BY version_no DESC LIMIT 1`, story, kind)
}
func (r *Repository) UpdateVersionBody(ctx context.Context, id, title, body string) (ProductStoryVersion, error) {
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `UPDATE product_story_versions SET title=?,body_md=? WHERE id=?`, title, body, id)
		return e
	})
	if e != nil {
		return ProductStoryVersion{}, dbError("update version body", e)
	}
	return r.GetVersion(ctx, id)
}
func (r *Repository) SwarmLinkForStory(ctx context.Context, story string) (*SwarmStoryLink, error) {
	var v SwarmStoryLink
	e := r.store.Reader.QueryRowContext(ctx, `SELECT id,swarm_id,name FROM swarm_projects WHERE story_id=? ORDER BY created_at DESC LIMIT 1`, story).Scan(&v.ProjectID, &v.SwarmID, &v.ProjectName)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("swarm link for story", e)
	}
	return &v, nil
}
