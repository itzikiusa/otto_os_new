package apiclient

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"time"
)

// Storage mirrors otto-core/api/proof.rs::ApiClientStorage. SQLite counts bytes
// from record headers; full request/response/step payloads are never decoded.
type Storage struct {
	HistoryRows          int64 `json:"history_rows"`
	HistoryBytes         int64 `json:"history_bytes"`
	RunRows              int64 `json:"run_rows"`
	StepRows             int64 `json:"step_rows"`
	RunBytes             int64 `json:"run_bytes"`
	MaxRunsPerAutomation int64 `json:"max_runs_per_automation"`
}

func (r *Repository) StorageStats(ctx context.Context, wid string) (Storage, error) {
	var out Storage
	var steps int64
	if e := r.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*),COALESCE(SUM(octet_length(request_json)+octet_length(response_json)),0) FROM api_history WHERE workspace_id=?", wid).Scan(&out.HistoryRows, &out.HistoryBytes); e != nil {
		return out, e
	}
	if e := r.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*),COALESCE(SUM(steps_total),0),COALESCE(SUM(octet_length(record_json)),0) FROM api_automation_runs WHERE workspace_id=?", wid).Scan(&out.RunRows, &out.StepRows, &out.RunBytes); e != nil {
		return out, e
	}
	if e := r.store.Reader.QueryRowContext(ctx, "SELECT COALESCE(SUM(octet_length(s.result_json)),0) FROM api_automation_runs r JOIN api_automation_run_steps s ON s.run_id=r.id WHERE r.workspace_id=?", wid).Scan(&steps); e != nil {
		return out, e
	}
	out.RunBytes += steps
	e := r.store.Reader.QueryRowContext(ctx, "SELECT COALESCE(MAX(c),0) FROM (SELECT COUNT(*) AS c FROM api_automation_runs WHERE workspace_id=? GROUP BY automation_id)", wid).Scan(&out.MaxRunsPerAutomation)
	return out, e
}
func (r *Repository) PruneHistory(ctx context.Context, wid string, maxRows, maxAgeDays int64) (uint64, error) {
	var deleted uint64
	now := chronotime.Now()
	minSecond := time.Date(chronotime.MinYear, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	// A cutoff outside Chrono's representable range disables age pruning. Check
	// before multiplication/subtraction, including arbitrarily large i64 input.
	if maxAgeDays > 0 && maxAgeDays <= (now.Unix()-minSecond)/86400 {
		cutoff, e := chronotime.FromUnix(now.Unix()-maxAgeDays*86400, now.Nanosecond())
		if e != nil {
			return 0, e
		}
		e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
			result, e := tx.ExecContext(ctx, "DELETE FROM api_history WHERE workspace_id=? AND executed_at<?", wid, cutoff.RFC3339())
			if e != nil {
				return e
			}
			n, e := result.RowsAffected()
			deleted += uint64(n)
			return e
		})
		if e != nil {
			return deleted, e
		}
	}
	if maxRows > 0 {
		e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
			result, e := tx.ExecContext(ctx, "DELETE FROM api_history WHERE workspace_id=? AND id IN (SELECT id FROM api_history WHERE workspace_id=? ORDER BY executed_at DESC,id DESC LIMIT -1 OFFSET ?)", wid, wid, maxRows)
			if e != nil {
				return e
			}
			n, e := result.RowsAffected()
			deleted += uint64(n)
			return e
		})
		if e != nil {
			return deleted, e
		}
	}
	return deleted, nil
}
func (r *Repository) PruneRuns(ctx context.Context, wid, automation string, keep int64) (uint64, error) {
	if keep <= 0 {
		return 0, nil
	}
	var deleted uint64
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		// Creation timestamps retain sub-millisecond order. ULID suffixes are
		// random within a millisecond, so use the ID only to break exact ties.
		selected := "SELECT id FROM api_automation_runs WHERE workspace_id=? AND automation_id=? AND status<>'running' ORDER BY created_at DESC,id DESC LIMIT -1 OFFSET ?"
		if _, e := tx.ExecContext(ctx, "DELETE FROM api_automation_run_steps WHERE run_id IN ("+selected+")", wid, automation, keep); e != nil {
			return e
		}
		result, e := tx.ExecContext(ctx, "DELETE FROM api_automation_runs WHERE id IN ("+selected+")", wid, automation, keep)
		if e != nil {
			return e
		}
		n, e := result.RowsAffected()
		deleted = uint64(n)
		return e
	})
	return deleted, e
}
func (r *Repository) RunAutomationIDs(ctx context.Context, wid string) ([]string, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT DISTINCT automation_id FROM api_automation_runs WHERE workspace_id=?", wid)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return nil, e
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
