package retention

import (
	"context"
	"database/sql"
	"fmt"
	"otto/internal/swarmrules"
	"strings"
)

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }
func arguments(ids []string) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

func (r *Repo) runTransaction(ctx context.Context, what string, fn func(*sql.Tx) error) error {
	began, completed := false, false
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		began = true
		err := fn(tx)
		completed = err == nil
		return err
	})
	if err != nil && !began {
		return dbError(what+" begin", err)
	}
	if err != nil && completed {
		return dbError(what+" commit", err)
	}
	return err
}
func (r *Repo) pruneRunHistory(ctx context.Context, cut string) (RunHistoryReport, error) {
	var v RunHistoryReport
	var e error
	if v.OttoRuns, v.OttoRunEvents, e = r.pruneOttoRuns(ctx, cut); e != nil {
		return RunHistoryReport{}, e
	}
	if v.SwarmRuns, e = r.pruneSwarmRuns(ctx, cut); e != nil {
		return RunHistoryReport{}, e
	}
	if v.SwarmMessages, e = r.deleteOlder(ctx, "swarm_messages", "created_at", cut); e != nil {
		return RunHistoryReport{}, e
	}
	q := fmt.Sprintf(`DELETE FROM goal_loop_iterations WHERE rowid IN (SELECT i.rowid FROM goal_loops l JOIN goal_loop_iterations i ON i.loop_id=l.id WHERE l.finished_at IS NOT NULL AND l.finished_at < ? AND l.status IN ('succeeded','exhausted','failed','stopped') AND i.idx < (SELECT MAX(m.idx) FROM goal_loop_iterations m WHERE m.loop_id=l.id) LIMIT %d)`, batch)
	v.GoalLoopIterations, e = r.deleteBatched(ctx, q, []any{cut}, "retention: goal_loop_iterations")
	if e != nil {
		return RunHistoryReport{}, e
	}
	return v, nil
}
func (r *Repo) pruneOttoRuns(ctx context.Context, cut string) (uint64, uint64, error) {
	var runs, events uint64
	for {
		ids, e := r.readIDs(ctx, fmt.Sprintf(`SELECT r.id FROM otto_runs r WHERE r.status IN ('completed','failed','rejected','cancelled') AND r.updated_at < ? AND r.proof_pack_id IS NULL AND NOT EXISTS(SELECT 1 FROM proof_packs p WHERE p.work_item_kind='otto_run' AND p.work_item_id=r.id) LIMIT %d`, batch), []any{cut}, "retention: otto_runs scan")
		if e != nil {
			return 0, 0, e
		}
		if len(ids) == 0 {
			return runs, events, nil
		}
		var gone []string
		var removed int64
		e = r.runTransaction(ctx, "retention: otto_runs", func(tx *sql.Tx) error {
			rows, e := tx.QueryContext(ctx, `DELETE FROM otto_runs WHERE id IN (`+marks(len(ids))+`) AND status IN ('completed','failed','rejected','cancelled') RETURNING id`, arguments(ids)...)
			if e != nil {
				return dbError("retention: otto_runs delete", e)
			}
			for rows.Next() {
				var id string
				if e = rows.Scan(&id); e != nil {
					rows.Close()
					return dbError("retention: otto_runs delete", e)
				}
				gone = append(gone, id)
			}
			e = rows.Err()
			closeErr := rows.Close()
			if e == nil {
				e = closeErr
			}
			if e != nil {
				return dbError("retention: otto_runs delete", e)
			}
			if len(gone) > 0 {
				v, e := tx.ExecContext(ctx, `DELETE FROM otto_run_events WHERE run_id IN (`+marks(len(gone))+`)`, arguments(gone)...)
				if e != nil {
					return dbError("retention: otto_run_events delete", e)
				}
				removed, e = v.RowsAffected()
				if e != nil {
					return dbError("retention: otto_run_events delete", e)
				}
			}
			return nil
		})
		if e != nil {
			return 0, 0, e
		}
		runs += uint64(len(gone))
		events += uint64(removed)
		if len(ids) < batch {
			return runs, events, nil
		}
		if e = pause(ctx); e != nil {
			return 0, 0, e
		}
	}
}
func (r *Repo) pruneSwarmRuns(ctx context.Context, cut string) (uint64, error) {
	var total uint64
	for {
		ids, e := r.readIDs(ctx, fmt.Sprintf(`SELECT id FROM swarm_runs WHERE finished_at IS NOT NULL AND finished_at < ? AND status IN ('done','error','stopped') LIMIT %d`, batch), []any{cut}, "retention: swarm_runs scan")
		if e != nil {
			return 0, e
		}
		if len(ids) == 0 {
			return total, nil
		}
		m := marks(len(ids))
		terminal := `status IN ('done','error','stopped')`
		counts := swarmrules.NotUnstartedScheduledStop("r")
		var deleted int64
		e = r.runTransaction(ctx, "retention: swarm_runs", func(tx *sql.Tx) error {
			q := `UPDATE swarms SET pruned_runs=pruned_runs+(SELECT COUNT(*) FROM swarm_runs r WHERE r.swarm_id=swarms.id AND r.id IN (` + m + `) AND r.` + terminal + ` AND ` + counts + `),pruned_cost_usd=pruned_cost_usd+(SELECT COALESCE(SUM(r.cost_usd),0.0) FROM swarm_runs r WHERE r.swarm_id=swarms.id AND r.id IN (` + m + `) AND r.` + terminal + ` AND ` + counts + `) WHERE id IN(SELECT swarm_id FROM swarm_runs WHERE id IN (` + m + `))`
			args := []any{}
			for i := 0; i < 3; i++ {
				args = append(args, arguments(ids)...)
			}
			if _, e := tx.ExecContext(ctx, q, args...); e != nil {
				return dbError("retention: swarm spend rollup", e)
			}
			v, e := tx.ExecContext(ctx, `DELETE FROM swarm_runs WHERE id IN (`+m+`) AND `+terminal, arguments(ids)...)
			if e != nil {
				return dbError("retention: swarm_runs delete", e)
			}
			deleted, e = v.RowsAffected()
			return dbError("retention: swarm_runs delete", e)
		})
		if e != nil {
			return 0, e
		}
		total += uint64(deleted)
		if len(ids) < batch {
			return total, nil
		}
		if e = pause(ctx); e != nil {
			return 0, e
		}
	}
}
