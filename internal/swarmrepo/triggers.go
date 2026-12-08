package swarmrepo

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
)

func (r *Repository) CreateTrigger(ctx context.Context, t NewTrigger) (SwarmChannelTrigger, error) {
	id := core.NewID()
	now := chronotime.Now().RFC3339()
	_, e := r.exec(ctx, "create trigger", `INSERT INTO swarm_channel_triggers(id,swarm_id,workspace_id,channel,match_chat,keyword,repo_path,auto_start,reply,enabled,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, t.SwarmID, t.WorkspaceID, t.Channel, t.MatchChat, t.Keyword, t.RepoPath, t.AutoStart, t.Reply, t.Enabled, t.CreatedBy, now, now)
	if e != nil {
		return SwarmChannelTrigger{}, e
	}
	return r.GetTrigger(ctx, id)
}
func (r *Repository) GetTrigger(ctx context.Context, id string) (SwarmChannelTrigger, error) {
	v, e := scanTrigger(r.store.Reader.QueryRowContext(ctx, "SELECT "+triggerColumns+" FROM swarm_channel_triggers WHERE id=?", id))
	return v, convertedError("get trigger", e)
}
func (r *Repository) ListTriggers(ctx context.Context, id string) ([]SwarmChannelTrigger, error) {
	return queryRows(ctx, r.store.Reader, "list triggers", "SELECT "+triggerColumns+" FROM swarm_channel_triggers WHERE swarm_id=? ORDER BY created_at", scanTrigger, id)
}
func (r *Repository) FindTriggers(ctx context.Context, workspace, channel string) ([]SwarmChannelTrigger, error) {
	return queryRows(ctx, r.store.Reader, "find triggers", "SELECT "+triggerColumns+" FROM swarm_channel_triggers WHERE workspace_id=? AND channel=? AND enabled=1 ORDER BY created_at DESC", scanTrigger, workspace, channel)
}
func (r *Repository) UpdateTrigger(ctx context.Context, id string, p TriggerPatch) (SwarmChannelTrigger, error) {
	c, e := r.GetTrigger(ctx, id)
	if e != nil {
		return c, e
	}
	_, e = r.exec(ctx, "update trigger", `UPDATE swarm_channel_triggers SET channel=?,match_chat=?,keyword=?,repo_path=?,auto_start=?,reply=?,enabled=?,updated_at=? WHERE id=?`, pick(p.Channel, c.Channel), pick(p.MatchChat, c.MatchChat), pick(p.Keyword, c.Keyword), pick(p.RepoPath, c.RepoPath), pick(p.AutoStart, c.AutoStart), pick(p.Reply, c.Reply), pick(p.Enabled, c.Enabled), chronotime.Now().RFC3339(), id)
	if e != nil {
		return SwarmChannelTrigger{}, e
	}
	return r.GetTrigger(ctx, id)
}
func (r *Repository) DeleteTrigger(ctx context.Context, id string) error {
	_, e := r.exec(ctx, "delete trigger", "DELETE FROM swarm_channel_triggers WHERE id=?", id)
	return e
}
