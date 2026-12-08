package canvas

import (
	"context"
	"otto/internal/chronotime"
)

func (r *Repo) AddRef(ctx context.Context, scene, session, workspace, user string) error {
	_, err := r.execute(ctx, "add canvas scene ref", `INSERT INTO canvas_scene_refs(scene_id,session_id,workspace_id,created_by,created_at) VALUES(?,?,?,?,?) ON CONFLICT(scene_id,session_id) DO NOTHING`, scene, session, workspace, user, chronotime.Now().RFC3339())
	return err
}
func (r *Repo) RemoveRef(ctx context.Context, scene, session string) error {
	_, err := r.execute(ctx, "remove canvas scene ref", `DELETE FROM canvas_scene_refs WHERE scene_id=? AND session_id=?`, scene, session)
	return err
}
func (r *Repo) ListRefsForSession(ctx context.Context, session string) ([]SceneSummary, error) {
	return r.list(ctx, "list canvas refs for session", `SELECT s.id,s.workspace_id,s.story_id,s.title,s.thumbnail,s.section,s.format,s.created_at,s.updated_at FROM canvas_scenes s JOIN canvas_scene_refs r ON r.scene_id=s.id WHERE r.session_id=? ORDER BY s.updated_at DESC`, session)
}
