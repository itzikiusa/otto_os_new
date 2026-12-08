package personalagentsrepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
)

func conflict(detail string) error { return core.Error{Kind: core.Conflict, Detail: detail} }
func readAutonomy(ctx context.Context, tx *sql.Tx, id, label string) (string, bool, error) {
	var raw string
	e := tx.QueryRowContext(ctx, `SELECT config_json FROM personal_agent_autonomy WHERE agent_id=?`, id).Scan(txt(&raw))
	if errors.Is(e, sql.ErrNoRows) {
		return "", false, nil
	}
	return raw, e == nil, dbError(label, e)
}
func (r *Repo) AdmitCapturedRun(ctx context.Context, id string, agent PersonalAgent, schedule *PersonalAgentSchedule, trigger, mode string, readOnly bool, goalID *string) (PersonalAgentRun, error) {
	var out PersonalAgentRun
	e := r.write(ctx, "begin personal agent admission", "commit personal agent admission", func(tx *sql.Tx) error {
		var eligible, busy int64
		e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM personal_agents WHERE id=? AND workspace_id=? AND admission_generation=? AND (?=0 OR enabled=1))`, agent.ID, agent.WorkspaceID, agent.AdmissionGeneration, trigger == "schedule" || mode == "proactive").Scan(integer{&eligible})
		if e != nil {
			return dbError("check personal agent eligibility", e)
		}
		e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM personal_agent_runs WHERE agent_id=? AND status='running')`, agent.ID).Scan(integer{&busy})
		if e != nil {
			return dbError("check personal agent overlap", e)
		}
		if eligible == 0 || busy != 0 {
			return conflict("personal agent dispatch is stale or already running")
		}
		if trigger == "schedule" {
			if schedule == nil {
				return conflict("scheduled dispatch requires its captured schedule")
			}
			res, e := tx.ExecContext(ctx, `UPDATE personal_agent_schedules SET admission_generation=admission_generation+1 WHERE id=? AND agent_id=? AND enabled=1 AND schedule_generation=? AND admission_generation=?`, schedule.ID, agent.ID, schedule.ScheduleGeneration, schedule.AdmissionGeneration)
			if e != nil {
				return dbError("claim personal agent schedule", e)
			}
			n, e := res.RowsAffected()
			if e != nil {
				return dbError("claim personal agent schedule", e)
			}
			if n != 1 {
				return conflict("personal agent schedule changed or was already dispatched")
			}
		}
		var claim *ProactiveStampClaim
		if mode == "proactive" {
			raw, _, e := readAutonomy(ctx, tx, agent.ID, "read proactive admission config")
			if e != nil {
				return e
			}
			cfg := parseAutonomy(raw)
			delta, _ := chronotime.DeltaSeconds(-86400)
			since, _ := chronotime.Now().CheckedAdd(delta)
			var used int64
			e = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM personal_agent_runs WHERE agent_id=? AND mode='proactive' AND started_at>=? AND `+proactiveSpendsBudget, agent.ID, since.RFC3339(), StoppedBeforeSession).Scan(integer{&used})
			if e != nil {
				return dbError("check proactive admission budget", e)
			}
			if used >= int64(min(max(cfg.Proactive.RunsPerDay, 1), 24)) {
				return conflict("proactive daily budget is exhausted")
			}
			index := -1
			for i, g := range cfg.Goals {
				if goalID != nil && g.ID == *goalID && g.Enabled && strings.TrimSpace(g.Text) != "" {
					index = i
					break
				}
			}
			if index < 0 {
				return conflict("proactive goal is no longer enabled")
			}
			goal := &cfg.Goals[index]
			admitted := stamp()
			claim = &ProactiveStampClaim{Previous: goal.LastRunAt, Admitted: admitted}
			goal.LastRunAt = &admitted
			body, e := autonomyJSON(cfg)
			if e != nil {
				return e
			}
			if _, e = tx.ExecContext(ctx, `UPDATE personal_agent_autonomy SET config_json=?,updated_at=? WHERE agent_id=?`, body, stamp(), agent.ID); e != nil {
				return dbError("claim proactive goal", e)
			}
		}
		if _, e = tx.ExecContext(ctx, `UPDATE personal_agents SET admission_generation=admission_generation+1 WHERE id=?`, agent.ID); e != nil {
			return dbError("consume personal agent dispatch", e)
		}
		var scheduleID *string
		if schedule != nil {
			scheduleID = &schedule.ID
		}
		out, e = insertRun(ctx, tx, id, NewAgentRun{AgentID: agent.ID, ScheduleID: scheduleID, WorkspaceID: agent.WorkspaceID, Trigger: trigger}, mode, readOnly, goalID)
		out.ProactiveStamp = claim
		return e
	})
	if e == nil && mode == "proactive" {
		invalidateAutonomy(r.store, agent.ID)
	}
	return out, e
}
func (r *Repo) ReleaseUnstartedProactiveGoal(ctx context.Context, runID, agentID, goalID string, claim ProactiveStampClaim) (bool, error) {
	released := false
	now := stamp()
	e := r.write(ctx, "begin unstarted proactive release", "commit unstarted proactive release", func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE personal_agent_runs SET status='error',error=?,finished_at=? WHERE id=? AND agent_id=? AND status='running' AND session_id IS NULL AND mode='proactive' AND goal_id=?`, StoppedBeforeSession, now, runID, agentID, goalID)
		if e != nil {
			return dbError("stop unstarted proactive run", e)
		}
		n, e := res.RowsAffected()
		if e != nil {
			return dbError("stop unstarted proactive run", e)
		}
		if n != 1 {
			return nil
		}
		released = true
		raw, present, e := readAutonomy(ctx, tx, agentID, "read proactive release config")
		if e != nil {
			return e
		}
		if !present {
			return nil
		}
		var cfg AgentAutonomy
		if e := cfg.UnmarshalJSON([]byte(raw)); e != nil {
			return nil
		}
		for i := range cfg.Goals {
			goal := &cfg.Goals[i]
			if goal.ID != goalID {
				continue
			}
			if goal.LastRunAt == nil || *goal.LastRunAt != claim.Admitted {
				return nil
			}
			goal.LastRunAt = claim.Previous
			body, e := autonomyJSON(cfg)
			if e != nil {
				return e
			}
			_, e = tx.ExecContext(ctx, `UPDATE personal_agent_autonomy SET config_json=?,updated_at=? WHERE agent_id=? AND config_json=?`, body, now, agentID, raw)
			return dbError("restore proactive goal stamp", e)
		}
		return nil
	})
	if e != nil {
		return false, e
	}
	if released {
		invalidateAutonomy(r.store, agentID)
	}
	return released, nil
}
