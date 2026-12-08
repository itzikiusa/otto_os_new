package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"sync"
)

type ProgressStore struct{ db *state.Store }

func NewProgressStore(db *state.Store) *ProgressStore { return &ProgressStore{db} }

var repairs = struct {
	sync.Mutex
	active  map[repairKey]bool
	workers chan struct{}
}{active: map[repairKey]bool{}, workers: make(chan struct{}, 2)}

type repairKey struct {
	db *state.Store
	id string
}

func progressBusy() error { return conflict("workflow progress busy; retry shortly") }
func (s *ProgressStore) repair(ctx context.Context, id string) error {
	key := repairKey{s.db, id}
	repairs.Lock()
	if repairs.active[key] {
		repairs.Unlock()
		return progressBusy()
	}
	select {
	case repairs.workers <- struct{}{}:
	default:
		repairs.Unlock()
		return progressBusy()
	}
	repairs.active[key] = true
	repairs.Unlock()
	defer func() { repairs.Lock(); delete(repairs.active, key); repairs.Unlock(); <-repairs.workers }()
	ctx = context.WithoutCancel(ctx)
	var body string
	var rev int64
	var missing bool
	if e := s.db.Reader.QueryRowContext(ctx, "SELECT nodes_json,rev,progress_json IS NULL FROM workflow_runs WHERE id=?", id).Scan(&body, &rev, &missing); e != nil {
		return dbError("read workflow repair", e)
	}
	if missing {
		var nodes []json.RawMessage
		if e := json.Unmarshal([]byte(body), &nodes); e != nil {
			return dbError("workflow projection", e)
		}
		summary := []any{}
		for _, n := range nodes {
			p, e := projectValue(n, false)
			if e != nil {
				return e
			}
			summary = append(summary, p)
		}
		projection, e := wire(summary)
		if e != nil {
			return e
		}
		e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
			res, e := tx.ExecContext(ctx, "UPDATE workflow_runs SET progress_json=?,rev=rev+1 WHERE id=? AND rev=? AND nodes_json=? AND progress_json IS NULL", projection, id, rev, body)
			if e != nil {
				return e
			}
			n, e := res.RowsAffected()
			if e == nil && n == 0 {
				return progressBusy()
			}
			return e
		})
		if e != nil {
			return e
		}
	}
	for range 200 {
		var node, body string
		e := s.db.Reader.QueryRowContext(ctx, "SELECT node_id,checkpoint_json FROM workflow_checkpoints WHERE run_id=? AND summary_json IS NULL LIMIT 1", id).Scan(&node, &body)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		p, e := projectValue([]byte(body), true)
		if e != nil {
			return e
		}
		projection, e := wire(p)
		if e != nil {
			return e
		}
		e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
			res, e := tx.ExecContext(ctx, "UPDATE workflow_checkpoints SET summary_json=? WHERE run_id=? AND node_id=? AND checkpoint_json=? AND summary_json IS NULL", projection, id, node, body)
			if e != nil {
				return e
			}
			n, e := res.RowsAffected()
			if e != nil {
				return e
			}
			if n > 0 {
				_, e = tx.ExecContext(ctx, "UPDATE workflow_runs SET rev=rev+1,checkpoint_rev=checkpoint_rev+1 WHERE id=?", id)
			}
			return e
		})
		if e != nil {
			return e
		}
	}
	return progressBusy()
}

const progressColumns = "id,workflow_id,workspace_id,status,error,started_at,finished_at,rev,waiting_approval,approval_node_id,approved_by,created_by,approval_note,approved_at,workflow_version,proof_pack_id,resume_attempts,progress_json,checkpoint_rev,checkpoint_generation,hold_json,overview_json"

func (s *ProgressStore) Progress(ctx context.Context, id string, afterRev *int64) (json.RawMessage, error) {
	for attempt := 0; attempt < 2; attempt++ {
		tx, e := s.db.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if e != nil {
			return nil, e
		}
		values := make([]any, 22)
		ptrs := make([]any, len(values))
		for i := range values {
			ptrs[i] = &values[i]
		}
		e = tx.QueryRowContext(ctx, "SELECT "+progressColumns+" FROM workflow_runs WHERE id=?", id).Scan(ptrs...)
		if e != nil {
			tx.Rollback()
			return nil, dbError("workflow progress", e)
		}
		var missing bool
		e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM workflow_checkpoints WHERE run_id=? AND summary_json IS NULL)", id).Scan(&missing)
		if e != nil {
			tx.Rollback()
			return nil, e
		}
		if values[17] == nil || missing {
			tx.Rollback()
			if attempt > 0 {
				return nil, progressBusy()
			}
			if e = s.repair(ctx, id); e != nil {
				return nil, e
			}
			continue
		}
		rev := values[7].(int64)
		if afterRev != nil && *afterRev == rev {
			tx.Rollback()
			b, e := wire(map[string]any{"changed": false, "rev": rev})
			return []byte(b), e
		}
		var total, done int64
		e = tx.QueryRowContext(ctx, "SELECT COUNT(*),COALESCE(SUM(json_extract(summary_json,'$.status')='success'),0) FROM workflow_checkpoints WHERE run_id=?", id).Scan(&total, &done)
		if e != nil {
			tx.Rollback()
			return nil, e
		}
		run := orderedjson.New()
		columns := []string{"id", "workflow_id", "workspace_id", "status", "error", "started_at", "finished_at", "rev", "waiting_approval", "approval_node_id", "approved_by", "created_by", "approval_note", "approved_at", "workflow_version", "proof_pack_id", "resume_attempts", "progress_json", "checkpoint_rev", "checkpoint_generation"}
		for _, i := range []int{0, 1, 2, 3, 4, 5, 6, 9, 10, 11, 12, 13, 15} {
			run.Set(columns[i], values[i])
		}
		for _, i := range []int{7, 16, 18, 19} {
			run.Set(columns[i], values[i])
		}
		run.Set("workflow_version", values[14])
		waiting := false
		switch v := values[8].(type) {
		case int64:
			waiting = v != 0
		case bool:
			waiting = v
		}
		run.Set("waiting_approval", waiting)
		raw, ok := values[17].(string)
		if !ok {
			tx.Rollback()
			return nil, invalid("workflow projection is not text")
		}
		nodes, e := orderedjson.Decode([]byte(raw))
		if e != nil {
			tx.Rollback()
			return nil, e
		}
		// The 79d view merges summaries into its retained run object. Explicit
		// nulls retire the held projection after Resume or Stop.
		run.Set("hold", nil)
		run.Set("overview", nil)
		holdRaw, hasHold := values[20].(string)
		if hasHold {
			if hold := pausedHold(RunStatus(values[3].(string)), &holdRaw); hold != nil {
				overviewRaw, _ := values[21].(string)
				run.Set("hold", hold)
				run.Set("overview", pausedOverview(rev, hold, countRunSteps(raw), historyOverview(&overviewRaw, rev)))
			}
		}
		run.Set("nodes", nodes)
		run.Set("summary", true)
		run.Set("input", nil)
		run.Set("checkpoints", []any{})
		run.Set("checkpoint_count", total)
		run.Set("checkpoint_done", done)
		tx.Rollback()
		out := orderedjson.New()
		out.Set("changed", true)
		out.Set("rev", rev)
		out.Set("run", run)
		return orderedjson.Marshal(out)
	}
	return nil, progressBusy()
}
func (s *ProgressStore) Detail(ctx context.Context, id, node string, checkpoint bool) (json.RawMessage, error) {
	tx, e := s.db.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var rev int64
	e = tx.QueryRowContext(ctx, "SELECT rev FROM workflow_runs WHERE id=?", id).Scan(&rev)
	if e != nil {
		return nil, dbError("workflow detail revision", e)
	}
	var raw string
	if checkpoint {
		e = tx.QueryRowContext(ctx, "SELECT checkpoint_json FROM workflow_checkpoints WHERE run_id=? AND node_id=?", id, node).Scan(&raw)
		if e != nil {
			return nil, dbError("checkpoint detail", e)
		}
	} else {
		e = tx.QueryRowContext(ctx, "SELECT nodes_json FROM workflow_runs WHERE id=?", id).Scan(&raw)
		if e != nil {
			return nil, e
		}
		var nodes []json.RawMessage
		if e = json.Unmarshal([]byte(raw), &nodes); e != nil {
			return nil, e
		}
		found := false
		for _, n := range nodes {
			if key, ok := stringSpec(bindingFields(n), "node_id"); ok && key == node {
				raw = string(n)
				found = true
				break
			}
		}
		if !found {
			return nil, core.Error{Kind: core.NotFound, Detail: "workflow node not found"}
		}
	}
	body, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		return nil, e
	}
	version, e := detailVersion([]byte(raw))
	if e != nil {
		return nil, e
	}
	return orderedjson.Marshal(map[string]any{"rev": rev, "detail_version": version, "body": body})
}
func (s *ProgressStore) CheckpointPage(ctx context.Context, id string, generation *int64, after int64, limit int) (json.RawMessage, error) {
	if _, e := s.Progress(ctx, id, nil); e != nil {
		return nil, e
	}
	tx, e := s.db.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var current, rev int64
	if e = tx.QueryRowContext(ctx, "SELECT checkpoint_generation,checkpoint_rev FROM workflow_runs WHERE id=?", id).Scan(&current, &rev); e != nil {
		return nil, e
	}
	if generation != nil && *generation != current {
		return nil, conflict("checkpoint list reset; reload checkpoints")
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 200 {
		limit = 200
	}
	rows, e := tx.QueryContext(ctx, "SELECT rowid,summary_json FROM workflow_checkpoints WHERE run_id=? AND rowid>? ORDER BY rowid LIMIT ?", id, after, limit+1)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	items := []any{}
	last := after
	more := false
	for rows.Next() {
		var rowid int64
		var raw *string
		if e = rows.Scan(&rowid, &raw); e != nil {
			return nil, e
		}
		if len(items) >= limit {
			more = true
			break
		}
		if raw == nil {
			return nil, progressBusy()
		}
		v, e := orderedjson.Decode([]byte(*raw))
		if e != nil {
			return nil, e
		}
		items = append(items, v)
		last = rowid
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	var next *int64
	if more {
		next = &last
	}
	return orderedjson.Marshal(map[string]any{"checkpoint_rev": rev, "generation": current, "items": items, "next_after": next})
}
func (s *ProgressStore) RunSummaries(ctx context.Context, workflow string) ([]json.RawMessage, error) {
	rows, e := s.db.Reader.QueryContext(ctx, "SELECT id,workflow_id,status,started_at,rev FROM workflow_runs WHERE workflow_id=? ORDER BY started_at DESC,id LIMIT 50", workflow)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var v struct {
			ID         string `json:"id"`
			WorkflowID string `json:"workflow_id"`
			Status     string `json:"status"`
			StartedAt  string `json:"started_at"`
			Rev        int64  `json:"rev"`
		}
		if e = rows.Scan(&v.ID, &v.WorkflowID, &v.Status, &v.StartedAt, &v.Rev); e != nil {
			return nil, e
		}
		raw, e := orderedjson.Marshal(v)
		if e != nil {
			return nil, e
		}
		out = append(out, raw)
	}
	return out, rows.Err()
}
