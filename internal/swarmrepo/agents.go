package swarmrepo

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"otto/internal/core"
)

func (r *Repository) ListAgents(ctx context.Context, id string) ([]SwarmAgent, error) {
	return queryRows(ctx, r.store.Reader, "list agents", "SELECT "+agentColumns+" FROM swarm_agents WHERE swarm_id=? ORDER BY order_idx,created_at", scanAgent, id)
}
func (r *Repository) ListScheduledAgents(ctx context.Context) ([]SwarmAgent, error) {
	return queryRows(ctx, r.store.Reader, "list scheduled agents", "SELECT "+prefixedColumns("a", agentColumns)+" FROM swarm_agents a JOIN swarms s ON s.id=a.swarm_id WHERE a.status='active' AND s.status='active' AND a.schedule_json IS NOT NULL", scanAgent)
}
func (r *Repository) GetAgent(ctx context.Context, id string) (SwarmAgent, error) {
	v, e := scanAgent(r.store.Reader.QueryRowContext(ctx, "SELECT "+agentColumns+" FROM swarm_agents WHERE id=?", id))
	if e != nil {
		return v, convertedError("get agent", e)
	}
	return v, nil
}
func (r *Repository) CreateAgent(ctx context.Context, a NewAgent) (SwarmAgent, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	skills, e := jsonText(a.Skills)
	if e != nil {
		return SwarmAgent{}, e
	}
	var schedule *string
	if a.Schedule != nil {
		merged, e := MergeAgentSchedule(nil, *a.Schedule, chronotime.Now().RFC3339())
		if e != nil {
			return SwarmAgent{}, e
		}
		v := string(merged)
		schedule = &v
	}
	_, e = r.exec(ctx, "create agent", `INSERT INTO swarm_agents(id,swarm_id,workspace_id,name,title,reports_to,provider,model,soul_name,soul_md,specialization,scope_md,skills_json,schedule_json,cwd_mode,avatar,status,order_idx,created_by,created_at,updated_at)VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'active',?,?,?,?)`, id, a.SwarmID, a.WorkspaceID, a.Name, a.Title, a.ReportsTo, a.Provider, a.Model, a.SoulName, a.SoulMD, a.Specialization, a.ScopeMD, skills, schedule, a.CWDMode, a.Avatar, a.OrderIdx, a.CreatedBy, now, now)
	if e != nil {
		return SwarmAgent{}, e
	}
	return r.GetAgent(ctx, id)
}
func (r *Repository) UpdateAgent(ctx context.Context, id string, p AgentPatch) (SwarmAgent, error) {
	e := r.transaction(ctx, "begin agent edit", "commit agent edit", func(tx *sql.Tx) error {
		cur, e := scanAgent(tx.QueryRowContext(ctx, "SELECT "+agentColumns+" FROM swarm_agents WHERE id=?", id))
		if e != nil {
			return convertedError("get agent for edit", e)
		}
		skills, e := patchedJSONText(p.Skills, cur.Skills)
		if e != nil {
			return e
		}
		schedule := cur.Schedule
		if p.Schedule != nil {
			schedule = *p.Schedule
			if schedule != nil {
				merged, e := MergeAgentSchedule(cur.Schedule, *schedule, chronotime.Now().RFC3339())
				if e != nil {
					return e
				}
				schedule = &merged
			}
		}
		scheduleText := materializedOptionalJSONText(schedule)
		_, e = txExec(ctx, tx, "update agent", `UPDATE swarm_agents SET name=?,title=?,reports_to=?,provider=?,model=?,soul_name=?,soul_md=?,specialization=?,scope_md=?,skills_json=?,schedule_json=?,cwd_mode=?,avatar=?,status=?,order_idx=?,updated_at=? WHERE id=?`, pick(p.Name, cur.Name), pick(p.Title, cur.Title), pick(p.ReportsTo, cur.ReportsTo), pick(p.Provider, cur.Provider), pick(p.Model, cur.Model), pick(p.SoulName, cur.SoulName), pick(p.SoulMD, cur.SoulMD), pick(p.Specialization, cur.Specialization), pick(p.ScopeMD, cur.ScopeMD), skills, scheduleText, pick(p.CWDMode, cur.CWDMode), pick(p.Avatar, cur.Avatar), pick(p.Status, cur.Status), pick(p.OrderIdx, cur.OrderIdx), chronotime.Now().RFC3339(), id)
		return e
	})
	if e != nil {
		return SwarmAgent{}, e
	}
	return r.GetAgent(ctx, id)
}
func (r *Repository) DeleteAgent(ctx context.Context, id string) error {
	_, e := r.exec(ctx, "delete agent", "DELETE FROM swarm_agents WHERE id=?", id)
	return e
}
