package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/expr"
	"otto/internal/orderedjson"
	"otto/internal/state"
)

type TriggersStore struct{ db *state.Store }

func NewTriggersStore(db *state.Store) *TriggersStore { return &TriggersStore{db} }

type NewWorkflowTrigger struct {
	WorkflowID, Kind string
	Spec             json.RawMessage
	Enabled          bool
}

const triggerColumns = "id,workflow_id,kind,spec_json,enabled,created_at,armed_at,admission_generation"

func scanTrigger(row rowScanner) (v WorkflowTrigger, e error) {
	var raw, created string
	var armed *string
	e = row.Scan(&v.ID, &v.WorkflowID, &v.Kind, &raw, &v.Enabled, &created, &armed, &v.AdmissionGeneration)
	if e != nil {
		return
	}
	if _, err := orderedjson.Decode([]byte(raw)); err != nil {
		raw = "{}"
	}
	v.Spec = json.RawMessage(raw)
	v.CreatedAt, e = chronotime.ParseRFC3339(created)
	if e != nil {
		return
	}
	if armed != nil {
		if t, err := chronotime.ParseRFC3339(*armed); err == nil {
			v.ArmedAt = &t
		}
	}
	return
}
func (s *TriggersStore) Get(ctx context.Context, id string) (WorkflowTrigger, error) {
	v, e := scanTrigger(s.db.Reader.QueryRowContext(ctx, "SELECT "+triggerColumns+" FROM workflow_triggers WHERE id=?", id))
	return v, dbError("workflow trigger", e)
}
func (s *TriggersStore) list(ctx context.Context, where string, arg string) ([]WorkflowTrigger, error) {
	rows, e := s.db.Reader.QueryContext(ctx, "SELECT "+triggerColumns+" FROM workflow_triggers WHERE "+where+" ORDER BY created_at", arg)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []WorkflowTrigger{}
	for rows.Next() {
		v, e := scanTrigger(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *TriggersStore) List(ctx context.Context, workflow string) ([]WorkflowTrigger, error) {
	return s.list(ctx, "workflow_id=?", workflow)
}
func (s *TriggersStore) ListEnabledByKind(ctx context.Context, kind string) ([]WorkflowTrigger, error) {
	return s.list(ctx, "enabled=1 AND kind=?", kind)
}
func (s *TriggersStore) Create(ctx context.Context, n NewWorkflowTrigger, actor *string) (v WorkflowTrigger, e error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	raw, e := valueWire(n.Spec)
	if e != nil {
		return v, e
	}
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO workflow_triggers(id,workflow_id,kind,spec_json,enabled,created_at,armed_at,updated_by,updated_by_at) VALUES(?,?,?,?,?,?,?,?,CASE WHEN ? IS NULL THEN NULL ELSE ? END)`, id, n.WorkflowID, n.Kind, raw, n.Enabled, now, now, actor, actor, now)
		if e != nil {
			return e
		}
		v, e = scanTrigger(tx.QueryRowContext(ctx, "SELECT "+triggerColumns+" FROM workflow_triggers WHERE id=?", id))
		return e
	})
	return v, dbError("create trigger", e)
}

var scheduleKeys = []string{"cadence", "every_min", "at", "weekday", "expr", "timezone", "run_at"}

func scheduleChanged(a, b json.RawMessage) bool {
	am, bm := bindingFields(a), bindingFields(b)
	for _, k := range scheduleKeys {
		av, aok := am[k]
		bv, bok := bm[k]
		if aok != bok {
			return true
		}
		if aok {
			at, _ := valueWire(av)
			bt, _ := valueWire(bv)
			if at != bt {
				return true
			}
		}
	}
	return false
}
func (s *TriggersStore) Update(ctx context.Context, id string, spec *json.RawMessage, enabled *bool, actor *string) (v WorkflowTrigger, e error) {
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		old, e := scanTrigger(tx.QueryRowContext(ctx, "SELECT "+triggerColumns+" FROM workflow_triggers WHERE id=?", id))
		if e != nil {
			return e
		}
		raw := old.Spec
		if spec != nil {
			raw = *spec
		}
		newEnabled := old.Enabled
		if enabled != nil {
			newEnabled = *enabled
		}
		changed := scheduleChanged(old.Spec, raw)
		var armed *string
		if !old.Enabled && newEnabled || changed {
			s := chronotime.Now().RFC3339()
			armed = &s
		}
		previous, _ := orderedjson.Decode(old.Spec)
		vraw, e := orderedjson.Decode(raw)
		if e != nil {
			return e
		}
		if obj, ok := vraw.(*orderedjson.Object); ok { // Rebuild preserving source IndexMap order with client last_run removed.
			replacement := orderedjson.New()
			obj.Range(func(k string, v any) bool {
				if k != "last_run" {
					replacement.Set(k, v)
				}
				return true
			})
			m := bindingFields(raw)
			kind, _ := stringSpec(m, "cadence")
			reset := old.Kind == "schedule" && kind == "once" && changed
			if !reset {
				if om, ok := previous.(*orderedjson.Object); ok {
					if cursor, ok := om.Get("last_run"); ok {
						replacement.Set("last_run", cursor)
					}
				}
			}
			vraw = replacement
		}
		text, e := wire(vraw)
		if e != nil {
			return e
		}
		var author *string
		if spec != nil {
			author = actor
		}
		delta := 0
		if !expr.ValueEqual(previous, vraw) || old.Enabled != newEnabled || author != nil {
			delta = 1
		}
		v, e = scanTrigger(tx.QueryRowContext(ctx, `UPDATE workflow_triggers SET spec_json=?,enabled=?,armed_at=COALESCE(?,armed_at),admission_generation=admission_generation+?,updated_by=COALESCE(?,updated_by),updated_by_at=CASE WHEN ? IS NULL THEN updated_by_at ELSE ? END WHERE id=? RETURNING `+triggerColumns, text, newEnabled, armed, delta, author, author, chronotime.Now().RFC3339(), id))
		return e
	})
	return v, dbError("update trigger", e)
}

// ClaimImmediateRun checks that the saved trigger still authorizes the captured
// input. Eligibility, overlap and insertion share the same writer transaction.
func (s *TriggersStore) ClaimImmediateRun(ctx context.Context, captured WorkflowTrigger, workflow Workflow, input json.RawMessage) (v *WorkflowRun, e error) {
	if !captured.Enabled || captured.WorkflowID != workflow.ID || (captured.Kind != "event" && captured.Kind != "webhook") {
		return nil, conflict("The trigger changed before the run started")
	}
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		var current, active bool
		e := tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM workflow_triggers t JOIN workflows w ON w.id=t.workflow_id
			WHERE t.id=? AND t.workflow_id=? AND w.workspace_id=? AND t.kind=? AND t.enabled=1 AND t.admission_generation=?
		), EXISTS(
			SELECT 1 FROM workflow_runs WHERE workflow_id=? AND status IN ('pending','running')
		)`, captured.ID, workflow.ID, workflow.WorkspaceID, captured.Kind, captured.AdmissionGeneration, workflow.ID).Scan(&current, &active)
		if e != nil {
			return e
		}
		if !current {
			return conflict("The trigger changed before the run started")
		}
		if active {
			return nil
		}
		r, e := insertRunVersion(ctx, tx, workflow.ID, workflow.WorkspaceID, input, nil, &workflow.Version)
		if e == nil {
			v = &r
		}
		return e
	})
	return v, dbError("immediate workflow admission", e)
}

func (s *TriggersStore) ClaimScheduledRun(ctx context.Context, captured WorkflowTrigger, workspace string, input json.RawMessage, now string) (v *WorkflowRun, e error) {
	if !captured.Enabled || captured.Kind != "schedule" {
		return nil, nil
	}
	m := bindingFields(captured.Spec)
	var cursor *string
	if c, ok := stringSpec(m, "last_run"); ok {
		cursor = &c
	}
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE workflow_triggers SET spec_json=json_set(spec_json,'$.last_run',?) WHERE id=? AND workflow_id=? AND kind='schedule' AND enabled=1 AND admission_generation=? AND json_extract(spec_json,'$.last_run') IS ? AND EXISTS(SELECT 1 FROM workflows WHERE id=? AND workspace_id=?) AND NOT EXISTS(SELECT 1 FROM workflow_runs WHERE workflow_id=? AND status IN ('pending','running'))`, now, captured.ID, captured.WorkflowID, captured.AdmissionGeneration, cursor, captured.WorkflowID, workspace, captured.WorkflowID)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n == 0 {
			return nil
		}
		r, e := insertRun(ctx, tx, captured.WorkflowID, workspace, input, nil)
		if e == nil {
			v = &r
		}
		return e
	})
	return v, dbError("scheduled workflow admission", e)
}
func (s *TriggersStore) Delete(ctx context.Context, id string) error {
	return s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "DELETE FROM workflow_triggers WHERE id=?", id)
		return e
	})
}
func (s *TriggersStore) FindWebhook(ctx context.Context, workflow, token string) (WorkflowTrigger, error) {
	v, e := scanTrigger(s.db.Reader.QueryRowContext(ctx, "SELECT "+triggerColumns+" FROM workflow_triggers WHERE workflow_id=? AND kind='webhook' AND enabled=1 AND json_extract(spec_json,'$.token')=? LIMIT 1", workflow, token))
	if errors.Is(e, sql.ErrNoRows) {
		return v, core.Error{Kind: core.NotFound, Detail: "webhook trigger"}
	}
	return v, e
}
