package swarmrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/expr"
	"otto/internal/orderedjson"
)

var errScheduleChanged = errors.New("schedule changed")

func (r *Repository) ReserveScheduledRun(ctx context.Context, n NewRun, seen json.RawMessage, firedAt string) (*SwarmRun, error) {
	id := core.NewID()
	seenValue, e := orderedjson.DecodeMaterialized(seen)
	if e != nil {
		return nil, e
	}
	phase := "begin scheduled swarm run"
	e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var raw *string
		e := tx.QueryRowContext(ctx, "SELECT schedule_json FROM swarm_agents WHERE id=?", n.AgentID).Scan(&raw)
		if errors.Is(e, sql.ErrNoRows) || e == nil && raw == nil {
			return errScheduleChanged
		}
		if e != nil {
			return convertedError("read agent schedule", e)
		}
		value, e := orderedjson.Decode([]byte(*raw))
		if e != nil || !expr.ValueEqual(value, seenValue) {
			return errScheduleChanged
		}
		count, e := reserveRunOn(ctx, tx, id, n, false)
		if e != nil {
			return e
		}
		if count == 0 {
			return reservationConflict
		}
		count, e = txExec(ctx, tx, "advance agent schedule", "UPDATE swarm_agents SET schedule_json=json_set(schedule_json,'$.last_run',?) WHERE id=? AND schedule_json=?", firedAt, n.AgentID, *raw)
		if e != nil {
			return e
		}
		if count == 0 {
			return errScheduleChanged
		}
		phase = "commit scheduled swarm run"
		return nil
	})
	if errors.Is(e, errScheduleChanged) {
		return nil, nil
	}
	if e != nil {
		return nil, convertedError(phase, e)
	}
	v, e := r.GetRun(ctx, id)
	return &v, e
}
func (r *Repository) ReleaseUnstartedScheduledOccurrence(ctx context.Context, runID, agentID, firedAt string, previous *string) (bool, error) {
	stopped := false
	e := r.transaction(ctx, "begin unstarted scheduled release", "commit unstarted scheduled release", func(tx *sql.Tx) error {
		n, e := txExec(ctx, tx, "stop unstarted scheduled run", `UPDATE swarm_runs SET status='stopped',error=?,finished_at=? WHERE id=? AND agent_id=? AND status='queued' AND session_id IS NULL AND kind='scheduled' AND trigger='scheduled'`, UnstartedScheduledStop, chronotime.Now().RFC3339(), runID, agentID)
		if e != nil {
			return e
		}
		if n != 1 {
			return nil
		}
		stopped = true
		if previous != nil {
			_, e = txExec(ctx, tx, "restore scheduled cursor", "UPDATE swarm_agents SET schedule_json=json_set(schedule_json,'$.last_run',?) WHERE id=? AND json_extract(schedule_json,'$.last_run')=?", *previous, agentID, firedAt)
		} else {
			_, e = txExec(ctx, tx, "clear scheduled cursor", "UPDATE swarm_agents SET schedule_json=json_remove(schedule_json,'$.last_run') WHERE id=? AND json_extract(schedule_json,'$.last_run')=?", agentID, firedAt)
		}
		return e
	})
	return stopped, e
}
