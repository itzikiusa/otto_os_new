package swarmrepo

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"otto/internal/core"
)

func (r *Repository) ListAllActiveSwarms(ctx context.Context) ([]Swarm, error) {
	return queryRows(ctx, r.store.Reader, "list active swarms", "SELECT "+swarmColumns+" FROM swarms WHERE status='active'", scanSwarm)
}
func (r *Repository) CreateSwarm(ctx context.Context, s NewSwarm) (Swarm, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	config, e := jsonText(s.Config)
	if e != nil {
		return Swarm{}, e
	}
	_, e = r.exec(ctx, "create swarm", `INSERT INTO swarms(id,workspace_id,name,description,preset_slug,status,config_json,max_total_runs,max_cost_usd,max_runtime_secs,max_attempts,created_by,created_at,updated_at)VALUES(?,?,?,?,?,'paused',?,?,?,?,?,?,?,?)`, id, s.WorkspaceID, s.Name, s.Description, s.PresetSlug, config, s.MaxTotalRuns, s.MaxCostUSD, s.MaxRuntimeSecs, pick(s.MaxAttempts, int64(3)), s.CreatedBy, now, now)
	if e != nil {
		return Swarm{}, e
	}
	return r.GetSwarm(ctx, id)
}
func (r *Repository) UpdateSwarm(ctx context.Context, id string, p SwarmPatch) (Swarm, error) {
	return r.updateSwarm(ctx, id, p, false)
}

// UpdateSwarmMaterializedConfig is the explicit trusted boundary for a caller
// transforming a selected source Value (for example preset configuration).
// Only Config is an already-materialized projection; all other patch semantics
// are identical to UpdateSwarm. Fresh external Config input uses UpdateSwarm.
func (r *Repository) UpdateSwarmMaterializedConfig(ctx context.Context, id string, p SwarmPatch) (Swarm, error) {
	return r.updateSwarm(ctx, id, p, true)
}

func (r *Repository) updateSwarm(ctx context.Context, id string, p SwarmPatch, materializedConfig bool) (Swarm, error) {
	cur, e := r.GetSwarm(ctx, id)
	if e != nil {
		return Swarm{}, e
	}
	var config string
	if materializedConfig && p.Config != nil {
		config, e = materializedJSONText(*p.Config)
	} else {
		config, e = patchedJSONText(p.Config, cur.Config)
	}
	if e != nil {
		return Swarm{}, e
	}
	now := chronotime.Now().RFC3339()
	_, e = r.exec(ctx, "update swarm", `UPDATE swarms SET name=?,description=?,status=?,config_json=?,max_total_runs=?,max_cost_usd=?,max_runtime_secs=?,max_attempts=?,updated_at=?,prompt_updated_by=COALESCE(?,prompt_updated_by),prompt_updated_at=CASE WHEN ? IS NULL THEN prompt_updated_at ELSE ? END WHERE id=?`, pick(p.Name, cur.Name), pick(p.Description, cur.Description), pick(p.Status, cur.Status), config, pick(p.MaxTotalRuns, cur.MaxTotalRuns), pick(p.MaxCostUSD, cur.MaxCostUSD), pick(p.MaxRuntimeSecs, cur.MaxRuntimeSecs), pick(p.MaxAttempts, cur.MaxAttempts), now, p.PromptUpdatedBy, p.PromptUpdatedBy, now, id)
	if e != nil {
		return Swarm{}, e
	}
	return r.GetSwarm(ctx, id)
}
func (r *Repository) SetSwarmStatus(ctx context.Context, id, status string) error {
	now := chronotime.Now().RFC3339()
	var e error
	if status == "active" {
		_, e = r.exec(ctx, "set swarm status", "UPDATE swarms SET status='active',pause_reason=NULL,run_started_at=COALESCE(run_started_at,?),updated_at=? WHERE id=?", now, now, id)
	} else {
		_, e = r.exec(ctx, "set swarm status", "UPDATE swarms SET status=?,run_started_at=NULL,updated_at=? WHERE id=?", status, now, id)
	}
	return e
}
func (r *Repository) PauseSwarmWithReason(ctx context.Context, id, reason string) error {
	_, e := r.exec(ctx, "pause swarm with reason", "UPDATE swarms SET status='paused',pause_reason=?,run_started_at=NULL,updated_at=? WHERE id=?", reason, chronotime.Now().RFC3339(), id)
	return e
}
func (r *Repository) DeleteSwarm(ctx context.Context, id string) error {
	return r.transaction(ctx, "delete swarm begin", "delete swarm commit", func(tx *sql.Tx) error {
		for _, table := range []string{"swarm_messages", "swarm_goals", "swarm_channel_triggers", "swarm_runs", "swarm_tasks", "swarm_projects", "swarm_agents"} {
			if _, e := txExec(ctx, tx, "delete swarm children", "DELETE FROM "+table+" WHERE swarm_id=?", id); e != nil {
				return e
			}
		}
		_, e := txExec(ctx, tx, "delete swarm", "DELETE FROM swarms WHERE id=?", id)
		return e
	})
}
