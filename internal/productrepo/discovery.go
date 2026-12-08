package productrepo

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"otto/internal/core"
)

func (r *Repository) writeRequired(ctx context.Context, label, missing, query string, args ...any) error {
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		v, e := tx.ExecContext(ctx, query, args...)
		if e != nil {
			return dbError(label, e)
		}
		n, e := v.RowsAffected()
		if e != nil {
			return dbError(label, e)
		}
		if n == 0 {
			return core.Error{Kind: core.NotFound, Detail: missing}
		}
		return nil
	})
	if e != nil {
		if _, ok := e.(core.Error); ok {
			return e
		}
		return dbError(label, e)
	}
	return nil
}
func (r *Repository) CreateDiscoveryRun(ctx context.Context, a NewDiscoveryRun) (DiscoveryRun, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	e := r.write(ctx, "create discovery run", `INSERT INTO product_discovery_runs(id,story_id,workspace_id,swarm_id,project_id,status,brief_md,report_md,created_by,created_at,updated_at) VALUES(?,?,?,?,?,'running',?,NULL,?,?,?)`, id, a.StoryID, a.WorkspaceID, a.SwarmID, a.ProjectID, a.BriefMD, a.CreatedBy, now, now)
	if e != nil {
		return DiscoveryRun{}, e
	}
	v, e := r.GetDiscoveryRun(ctx, id)
	return required(v, e, "discovery run", id)
}
func (r *Repository) GetDiscoveryRun(ctx context.Context, id string) (*DiscoveryRun, error) {
	return optionalRow(ctx, r, "get discovery run", `SELECT `+DiscoveryRunColumns+` FROM product_discovery_runs WHERE id=?`, scanDiscoveryRun, id)
}
func (r *Repository) ListDiscoveryRunsForStory(ctx context.Context, story string) ([]DiscoveryRun, error) {
	return queryList(ctx, r, "list discovery runs for story", `SELECT `+DiscoveryRunColumns+` FROM product_discovery_runs WHERE story_id=? ORDER BY created_at DESC`, scanDiscoveryRun, story)
}
func (r *Repository) GetDiscoveryRunByProject(ctx context.Context, project string) (*DiscoveryRun, error) {
	return optionalRow(ctx, r, "get discovery run by project", `SELECT `+DiscoveryRunColumns+` FROM product_discovery_runs WHERE project_id=? ORDER BY created_at DESC LIMIT 1`, scanDiscoveryRun, project)
}
func (r *Repository) SetDiscoveryRunStatus(ctx context.Context, id, status string) error {
	return r.writeRequired(ctx, "set discovery run status", "discovery run "+id, `UPDATE product_discovery_runs SET status=?,updated_at=? WHERE id=?`, status, chronotime.Now().RFC3339(), id)
}
func (r *Repository) SetDiscoveryRunReport(ctx context.Context, id, report string) error {
	return r.writeRequired(ctx, "set discovery run report", "discovery run "+id, `UPDATE product_discovery_runs SET report_md=?,updated_at=? WHERE id=?`, report, chronotime.Now().RFC3339(), id)
}
func (r *Repository) CreateRefinementThread(ctx context.Context, a NewRefinementThread) (RefinementThread, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	e := r.write(ctx, "create refinement thread", `INSERT INTO product_refinement_threads(id,story_id,workspace_id,discovery_run_id,cwd,title,status,model,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,'active',?,?,?,?)`, id, a.StoryID, a.WorkspaceID, a.DiscoveryRunID, a.CWD, a.Title, a.Model, a.CreatedBy, now, now)
	if e != nil {
		return RefinementThread{}, e
	}
	v, e := r.GetRefinementThread(ctx, id)
	return required(v, e, "refinement thread", id)
}
func (r *Repository) GetRefinementThread(ctx context.Context, id string) (*RefinementThread, error) {
	return optionalRow(ctx, r, "get refinement thread", `SELECT `+RefinementThreadColumns+` FROM product_refinement_threads WHERE id=?`, scanRefinementThread, id)
}
func (r *Repository) ListRefinementThreadsForStory(ctx context.Context, story string) ([]RefinementThread, error) {
	return queryList(ctx, r, "list refinement threads for story", `SELECT `+RefinementThreadColumns+` FROM product_refinement_threads WHERE story_id=? ORDER BY created_at DESC`, scanRefinementThread, story)
}
func (r *Repository) ArchiveRefinementThread(ctx context.Context, id string) error {
	return r.writeRequired(ctx, "archive refinement thread", "refinement thread "+id, `UPDATE product_refinement_threads SET status='archived',updated_at=? WHERE id=?`, chronotime.Now().RFC3339(), id)
}
func (r *Repository) CreateRefinementMessage(ctx context.Context, a NewRefinementMessage) (RefinementMessage, error) {
	id := core.NewID()
	e := r.write(ctx, "create refinement message", `INSERT INTO product_refinement_messages(id,thread_id,role,body,meta_json,created_at) VALUES(?,?,?,?,?,?)`, id, a.ThreadID, a.Role, a.Body, a.MetaJSON, chronotime.Now().RFC3339())
	if e != nil {
		return RefinementMessage{}, e
	}
	v, e := optionalRow(ctx, r, "get refinement message", `SELECT `+RefinementMessageColumns+` FROM product_refinement_messages WHERE id=?`, scanRefinementMessage, id)
	return required(v, e, "refinement message", id)
}
func (r *Repository) ListRefinementMessages(ctx context.Context, id string) ([]RefinementMessage, error) {
	return queryList(ctx, r, "list refinement messages", `SELECT `+RefinementMessageColumns+` FROM product_refinement_messages WHERE thread_id=? ORDER BY created_at ASC`, scanRefinementMessage, id)
}
func (r *Repository) CreateDiscoveryChat(ctx context.Context, a NewDiscoveryChat) (DiscoveryChat, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	e := r.write(ctx, "create discovery chat", `INSERT INTO product_discovery_chats(id,story_id,workspace_id,cwd,title,status,model,created_by,created_at,updated_at) VALUES(?,?,?,?,?,'active',?,?,?,?)`, id, a.StoryID, a.WorkspaceID, a.CWD, a.Title, a.Model, a.CreatedBy, now, now)
	if e != nil {
		return DiscoveryChat{}, e
	}
	return r.chatRequired(ctx, id)
}
func (r *Repository) GetDiscoveryChat(ctx context.Context, id string) (*DiscoveryChat, error) {
	return optionalRow(ctx, r, "get discovery chat", `SELECT `+DiscoveryChatColumns+` FROM product_discovery_chats WHERE id=?`, scanDiscoveryChat, id)
}
func (r *Repository) chatRequired(ctx context.Context, id string) (DiscoveryChat, error) {
	v, e := r.GetDiscoveryChat(ctx, id)
	return required(v, e, "discovery chat", id)
}
func (r *Repository) ListDiscoveryChatsForStory(ctx context.Context, story string) ([]DiscoveryChat, error) {
	return queryList(ctx, r, "list discovery chats for story", `SELECT `+DiscoveryChatColumns+` FROM product_discovery_chats WHERE story_id=? ORDER BY created_at DESC`, scanDiscoveryChat, story)
}
func (r *Repository) GetDiscoveryChatMessages(ctx context.Context, id string) ([]DiscoveryChatMessage, error) {
	return queryList(ctx, r, "list discovery chat messages", `SELECT `+DiscoveryChatMessageColumns+` FROM product_discovery_chat_messages WHERE chat_id=? ORDER BY created_at ASC`, scanDiscoveryChatMessage, id)
}
func (r *Repository) AddDiscoveryChatMessage(ctx context.Context, a NewDiscoveryChatMessage) (DiscoveryChatMessage, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	e := r.write(ctx, "add discovery chat message", `INSERT INTO product_discovery_chat_messages(id,chat_id,role,body,actions_json,meta_json,created_at) VALUES(?,?,?,?,?,?,?)`, id, a.ChatID, a.Role, a.Body, a.ActionsJSON, a.MetaJSON, now)
	if e != nil {
		return DiscoveryChatMessage{}, e
	}
	_ = r.write(ctx, "update discovery chat timestamp", `UPDATE product_discovery_chats SET updated_at=? WHERE id=?`, now, a.ChatID)
	v, e := optionalRow(ctx, r, "get discovery chat message", `SELECT `+DiscoveryChatMessageColumns+` FROM product_discovery_chat_messages WHERE id=?`, scanDiscoveryChatMessage, id)
	return required(v, e, "discovery chat message", id)
}
func (r *Repository) SetDiscoveryChatStatus(ctx context.Context, id, status string) (DiscoveryChat, error) {
	e := r.writeRequired(ctx, "set discovery chat status", "discovery chat "+id, `UPDATE product_discovery_chats SET status=?,updated_at=? WHERE id=?`, status, chronotime.Now().RFC3339(), id)
	if e != nil {
		return DiscoveryChat{}, e
	}
	return r.chatRequired(ctx, id)
}
func (r *Repository) SetDiscoveryChatSession(ctx context.Context, id, session string) error {
	return r.writeRequired(ctx, "set discovery chat session", "discovery chat "+id, `UPDATE product_discovery_chats SET session_id=?,updated_at=? WHERE id=?`, session, chronotime.Now().RFC3339(), id)
}
