package databasechanges

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mattn/go-sqlite3"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/state"
	"strings"
)

type Repository struct{ pool *state.Store }

func NewRepository(s *state.Store) *Repository      { return &Repository{pool: s} }
func (r *Repository) UsesStore(s *state.Store) bool { return r != nil && r.pool == s }
func now() string                                   { return chronotime.Now().RFC3339() }
func conflict() error {
	return core.Error{Kind: core.Conflict, Detail: "change was modified or is not in the required state; refresh it"}
}
func db(e error) error {
	if e == nil {
		return nil
	}
	var c core.Error
	if errors.As(e, &c) {
		return e
	}
	return core.Error{Kind: core.Internal, Detail: "database changes: " + e.Error()}
}
func encode(v any) (string, error) { raw, e := orderedjson.Marshal(v); return string(raw), e }
func object(pairs ...any) *orderedjson.Object {
	o := orderedjson.New()
	for i := 0; i < len(pairs); i += 2 {
		o.Set(pairs[i].(string), pairs[i+1])
	}
	return o
}
func decode(raw string, dest any) error {
	if _, e := serdejson.ParseValue([]byte(raw)); e != nil {
		return core.Error{Kind: core.Internal, Detail: "invalid stored change: " + e.Error()}
	}
	if e := json.Unmarshal([]byte(raw), dest); e != nil {
		return core.Error{Kind: core.Internal, Detail: "invalid stored change: " + e.Error()}
	}
	return nil
}

// A persisted serde_json::Value is decoded and reserialized, rather than
// exposing the database's raw spelling, duplicate keys, or numeric text.
func storedValue(raw string) (json.RawMessage, error) {
	value, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "invalid stored change: " + e.Error()}
	}
	encoded, e := orderedjson.Marshal(value)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "invalid stored change: " + e.Error()}
	}
	return json.RawMessage(encoded), nil
}

var storedTargetSchema = serdejson.Schema{Name: "ChangeTarget", Fields: []serdejson.Field{{Name: "connection_id", Kind: serdejson.String, Required: true}, {Name: "node", Kind: serdejson.String, Required: true}}}

func decodeTargets(raw string, dest *[]Target) error {
	if _, e := serdejson.ParseField([]byte(raw), serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &storedTargetSchema}}); e != nil {
		return core.Error{Kind: core.Internal, Detail: "invalid stored change: " + e.Error()}
	}
	return decode(raw, dest)
}

const columns = `id,author_id,real_author_id,title,description,script,targets_json,revision,status,content_hash,executor_id,validation_json,approved_by,approved_real_by,approval_hash,cancellation_requested,created_at,updated_at`

type scanner interface{ Scan(...any) error }

func scanChange(row scanner) (c Change, e error) {
	var targets, validation string
	e = row.Scan(&c.ID, &c.AuthorID, &c.RealAuthorID, &c.Title, &c.Description, &c.Script, &targets, &c.Revision, &c.Status, &c.ContentHash, &c.ExecutorID, &validation, &c.ApprovedBy, &c.ApprovedRealBy, &c.ApprovalHash, &c.CancellationRequested, &c.CreatedAt, &c.UpdatedAt)
	if e != nil {
		return c, e
	}
	if e = decodeTargets(targets, &c.Targets); e != nil {
		return c, e
	}
	c.Validation, e = storedValue(validation)
	if e != nil {
		return c, e
	}
	return c, nil
}
func (r *Repository) Get(ctx context.Context, id string) (Change, error) {
	c, e := scanChange(r.pool.Reader.QueryRowContext(ctx, `SELECT `+columns+` FROM database_changes WHERE id=?`, id))
	if errors.Is(e, sql.ErrNoRows) {
		return c, core.Error{Kind: core.NotFound, Detail: "database change"}
	}
	return c, db(e)
}
func (r *Repository) List(ctx context.Context, before *string) ([]Change, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, `SELECT `+columns+` FROM database_changes WHERE (? IS NULL OR created_at<?) ORDER BY created_at DESC,id DESC LIMIT 100`, before, before)
	if e != nil {
		return nil, db(e)
	}
	defer rows.Close()
	out := []Change{}
	for rows.Next() {
		c, e := scanChange(rows)
		if e != nil {
			return nil, db(e)
		}
		out = append(out, c)
	}
	return out, db(rows.Err())
}
func event(ctx context.Context, tx *sql.Tx, id string, revision int64, action, actor, real string, data any) error {
	s, e := encode(data)
	if e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO database_change_events(id,change_id,revision,action,actor_id,real_actor_id,data_json,created_at) VALUES(?,?,?,?,?,?,?,?)`, core.NewID(), id, revision, action, actor, real, s, now())
	return db(e)
}
func ArtifactHash(c Change, executor string, snapshots []Snapshot) (string, error) {
	if snapshots == nil {
		snapshots = []Snapshot{}
	}
	s, e := encode(object("revision", c.Revision, "script", c.Script, "targets", snapshots, "executor", executor, "approval_policy", "independent-review-v1"))
	if e != nil {
		return "", e
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:]), nil
}
func (r *Repository) Create(ctx context.Context, input Input, actor, real string) (Change, error) {
	if input.Targets == nil {
		input.Targets = []Target{}
	}
	id, stamp := core.NewID(), now()
	targets, e := encode(input.Targets)
	if e != nil {
		return Change{}, e
	}
	e = r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO database_changes(id,author_id,real_author_id,title,description,script,targets_json,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,'draft',?,?)`, id, actor, real, input.Title, input.Description, input.Script, targets, stamp, stamp)
		if e != nil {
			return e
		}
		return event(ctx, tx, id, 1, "created", actor, real, input)
	})
	if e != nil {
		return Change{}, db(e)
	}
	return r.Get(ctx, id)
}
func changed(result sql.Result, e error) error {
	if e != nil {
		return db(e)
	}
	n, e := result.RowsAffected()
	if e != nil {
		return db(e)
	}
	if n != 1 {
		return conflict()
	}
	return nil
}
func (r *Repository) Revise(ctx context.Context, old Change, input Input, actor, real string) (Change, error) {
	if input.Targets == nil {
		input.Targets = []Target{}
	}
	targets, e := encode(input.Targets)
	if e != nil {
		return Change{}, e
	}
	e = r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		if e := changed(tx.ExecContext(ctx, `UPDATE database_changes SET title=?,description=?,script=?,targets_json=?,revision=revision+1,status='draft',content_hash='',executor_id=NULL,validation_json='{}',approved_by=NULL,approved_real_by=NULL,approval_hash=NULL,updated_at=? WHERE id=? AND revision=? AND status IN ('draft','validated','rejected','approved','awaiting_review')`, input.Title, input.Description, input.Script, targets, now(), old.ID, old.Revision)); e != nil {
			return e
		}
		return event(ctx, tx, old.ID, old.Revision+1, "revised", actor, real, input)
	})
	if e != nil {
		return Change{}, db(e)
	}
	return r.Get(ctx, old.ID)
}
func (r *Repository) Validate(ctx context.Context, old Change, executor string, snapshots []Snapshot, actor, real string) (Change, error) {
	if snapshots == nil {
		snapshots = []Snapshot{}
	}
	hash, e := ArtifactHash(old, executor, snapshots)
	if e != nil {
		return Change{}, e
	}
	validation, e := encode(object("targets", snapshots, "policy", "independent-review-v1", "note", "Preflight is not an execution guarantee"))
	if e != nil {
		return Change{}, e
	}
	e = r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		if e := changed(tx.ExecContext(ctx, `UPDATE database_changes SET status='validated',content_hash=?,executor_id=?,validation_json=?,approved_by=NULL,approved_real_by=NULL,approval_hash=NULL,updated_at=? WHERE id=? AND revision=? AND status IN ('draft','validated','rejected')`, hash, executor, validation, now(), old.ID, old.Revision)); e != nil {
			return e
		}
		return event(ctx, tx, old.ID, old.Revision, "validated", actor, real, object("hash", hash, "executor_id", executor))
	})
	if e != nil {
		return Change{}, db(e)
	}
	return r.Get(ctx, old.ID)
}
func (r *Repository) Transition(ctx context.Context, old Change, to, actor, real, note string) (Change, error) {
	valid := old.Status == "validated" && to == "awaiting_review" || old.Status == "awaiting_review" && (to == "approved" || to == "rejected") || (old.Status == "draft" || old.Status == "validated" || old.Status == "awaiting_review" || old.Status == "approved" || old.Status == "rejected") && to == "cancelled"
	if !valid {
		return Change{}, conflict()
	}
	if to == "approved" && (actor == old.AuthorID || real == old.RealAuthorID || actor == old.RealAuthorID || real == old.AuthorID) {
		return Change{}, core.Error{Kind: core.Forbidden, Detail: "independent approval required; authors cannot approve their own changes, including through impersonation"}
	}
	var a, b, h *string
	if to == "approved" {
		a = &actor
		b = &real
		h = &old.ContentHash
	}
	e := r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		if e := changed(tx.ExecContext(ctx, `UPDATE database_changes SET status=?,approved_by=?,approved_real_by=?,approval_hash=?,updated_at=? WHERE id=? AND revision=? AND status=? AND content_hash=?`, to, a, b, h, now(), old.ID, old.Revision, old.Status, old.ContentHash)); e != nil {
			return e
		}
		return event(ctx, tx, old.ID, old.Revision, to, actor, real, object("note", note, "content_hash", old.ContentHash))
	})
	if e != nil {
		return Change{}, db(e)
	}
	return r.Get(ctx, old.ID)
}
func (r *Repository) Claim(ctx context.Context, old Change, snapshots []Snapshot, actor, real string) ([]Attempt, error) {
	hash, e := ArtifactHash(old, actor, snapshots)
	if e != nil {
		return nil, e
	}
	if old.ExecutorID == nil || *old.ExecutorID != actor || old.ApprovalHash == nil || *old.ApprovalHash != old.ContentHash || hash != old.ContentHash {
		return nil, conflict()
	}
	e = r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		if e := changed(tx.ExecContext(ctx, `UPDATE database_changes SET status='running',updated_at=? WHERE id=? AND revision=? AND status='approved' AND content_hash=? AND approval_hash=content_hash AND executor_id=?`, now(), old.ID, old.Revision, old.ContentHash, actor)); e != nil {
			return e
		}
		for i, s := range snapshots {
			_, e := tx.ExecContext(ctx, `INSERT INTO database_change_attempts(id,change_id,connection_id,node,script,state,executor_id,content_hash,policy_revision,connection_fingerprint,ordinal) VALUES(?,?,?,?,?,'queued',?,?,?,?,?)`, core.NewID(), old.ID, s.Target.ConnectionID, s.Target.Node, old.Script, actor, old.ContentHash, s.PolicyRevision, s.ConnectionFingerprint, i)
			if e != nil {
				var se sqlite3.Error
				if errors.As(e, &se) && (se.ExtendedCode == sqlite3.ErrConstraintUnique || se.ExtendedCode == sqlite3.ErrConstraintPrimaryKey) {
					return core.Error{Kind: core.Conflict, Detail: "a target has an active or unresolved change; reconcile it before another execution"}
				}
				return e
			}
		}
		return event(ctx, tx, old.ID, old.Revision, "claimed", actor, real, object("hash", old.ContentHash))
	})
	if e != nil {
		return nil, db(e)
	}
	return r.Attempts(ctx, old.ID)
}
func (r *Repository) Attempts(ctx context.Context, id string) ([]Attempt, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, `SELECT id,change_id,connection_id,node,state,executor_id,ordinal,summary,started_at,finished_at FROM database_change_attempts WHERE change_id=? ORDER BY ordinal`, id)
	if e != nil {
		return nil, db(e)
	}
	defer rows.Close()
	out := []Attempt{}
	for rows.Next() {
		var a Attempt
		if e = rows.Scan(&a.ID, &a.ChangeID, &a.ConnectionID, &a.Node, &a.State, &a.ExecutorID, &a.Ordinal, &a.Summary, &a.StartedAt, &a.FinishedAt); e != nil {
			return nil, db(e)
		}
		out = append(out, a)
	}
	return out, db(rows.Err())
}
func (r *Repository) StartAttempt(ctx context.Context, id string) error {
	return db(changed(r.pool.Writer.ExecContext(ctx, `UPDATE database_change_attempts SET state='running',started_at=? WHERE id=? AND state='queued' AND EXISTS(SELECT 1 FROM database_changes c WHERE c.id=change_id AND c.status='running' AND c.cancellation_requested=0)`, now(), id)))
}
func (r *Repository) FinishAttempt(ctx context.Context, id string, success bool, completed *int) error {
	state, summary := "outcome_unknown", "Execution did not confirm completion. Inspect the database and reconcile before retrying."
	if success {
		state = "succeeded"
		summary = "Execution completed"
	}
	if completed != nil {
		if success {
			summary = fmt.Sprintf("Execution completed: %d statements confirmed.", *completed)
		} else {
			summary = fmt.Sprintf("%d statements confirmed before the batch stopped. Inspect the database and reconcile; no automatic retry.", *completed)
		}
	}
	return db(changed(r.pool.Writer.ExecContext(ctx, `UPDATE database_change_attempts SET state=?,summary=?,finished_at=? WHERE id=? AND state='running'`, state, summary, now(), id)))
}
func finishIn(ctx context.Context, tx *sql.Tx, id, actor, real string) error {
	if _, e := tx.ExecContext(ctx, `UPDATE database_change_attempts SET state='cancelled',finished_at=? WHERE change_id=? AND state='queued'`, now(), id); e != nil {
		return db(e)
	}
	if _, e := tx.ExecContext(ctx, `UPDATE database_change_attempts SET state='outcome_unknown',summary='Execution outcome was not recorded; inspect the target and reconcile before retrying.',finished_at=? WHERE change_id=? AND state='running'`, now(), id); e != nil {
		return db(e)
	}
	var status string
	if e := tx.QueryRowContext(ctx, `SELECT CASE WHEN SUM(state IN ('outcome_unknown','running'))>0 THEN 'outcome_unknown' WHEN SUM(state='succeeded')=COUNT(*) THEN 'succeeded' WHEN SUM(state IN ('succeeded','partially_applied'))>0 THEN 'partially_applied' WHEN (SELECT cancellation_requested FROM database_changes WHERE id=change_id)=1 THEN 'cancelled' ELSE 'failed' END FROM database_change_attempts WHERE change_id=?`, id).Scan(&status); e != nil {
		return db(e)
	}
	if e := changed(tx.ExecContext(ctx, `UPDATE database_changes SET status=?,updated_at=? WHERE id=? AND status IN ('running','outcome_unknown')`, status, now(), id)); e != nil {
		return e
	}
	var revision int64
	if e := tx.QueryRowContext(ctx, `SELECT revision FROM database_changes WHERE id=?`, id).Scan(&revision); e != nil {
		return db(e)
	}
	return event(ctx, tx, id, revision, status, actor, real, object())
}
func (r *Repository) Finish(ctx context.Context, id, actor, real string) (Change, error) {
	e := r.pool.WithWrite(ctx, func(tx *sql.Tx) error { return finishIn(ctx, tx, id, actor, real) })
	if e != nil {
		return Change{}, db(e)
	}
	return r.Get(ctx, id)
}
func (r *Repository) RequestCancel(ctx context.Context, old Change, actor, real string) (Change, error) {
	if old.Status != "running" {
		return r.Transition(ctx, old, "cancelled", actor, real, "")
	}
	e := r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		if e := changed(tx.ExecContext(ctx, `UPDATE database_changes SET cancellation_requested=1,status='outcome_unknown',updated_at=? WHERE id=? AND status='running'`, now(), old.ID)); e != nil {
			return e
		}
		if _, e := tx.ExecContext(ctx, `UPDATE database_change_attempts SET state='outcome_unknown',summary='Cancellation requested; inspect target before reconciliation' WHERE change_id=? AND state='running'`, old.ID); e != nil {
			return e
		}
		if _, e := tx.ExecContext(ctx, `UPDATE database_change_attempts SET state='cancelled',finished_at=? WHERE change_id=? AND state='queued'`, now(), old.ID); e != nil {
			return e
		}
		return event(ctx, tx, old.ID, old.Revision, "cancellation_requested", actor, real, object())
	})
	if e != nil {
		return Change{}, db(e)
	}
	return r.Get(ctx, old.ID)
}
func (r *Repository) Reconcile(ctx context.Context, old Change, attempt, outcome, note, actor, real string) (Change, error) {
	if old.Status != "outcome_unknown" || (outcome != "succeeded" && outcome != "failed" && outcome != "partially_applied") || len(strings.TrimSpace(note)) < 10 {
		return Change{}, core.Error{Kind: core.Invalid, Detail: "reconciliation requires an unknown attempt, succeeded/failed/partially_applied outcome, and evidence note of at least 10 characters"}
	}
	e := r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		if e := changed(tx.ExecContext(ctx, `UPDATE database_change_attempts SET state=?,summary=?,finished_at=? WHERE id=? AND change_id=? AND state='outcome_unknown'`, outcome, note, now(), attempt, old.ID)); e != nil {
			return e
		}
		if e := event(ctx, tx, old.ID, old.Revision, "reconciled", actor, real, object("attempt_id", attempt, "outcome", outcome, "evidence", note)); e != nil {
			return e
		}
		return finishIn(ctx, tx, old.ID, actor, real)
	})
	if e != nil {
		return Change{}, db(e)
	}
	return r.Get(ctx, old.ID)
}
func (r *Repository) RecoverInterrupted(ctx context.Context) (int64, error) {
	var n int64
	e := r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT id,revision FROM database_changes WHERE status='running' OR (status='outcome_unknown' AND NOT EXISTS(SELECT 1 FROM database_change_attempts a WHERE a.change_id=database_changes.id AND a.state IN ('outcome_unknown','running')))`)
		if e != nil {
			return e
		}
		type item struct {
			id       string
			revision int64
		}
		items := []item{}
		for rows.Next() {
			var v item
			if e = rows.Scan(&v.id, &v.revision); e != nil {
				rows.Close()
				return e
			}
			items = append(items, v)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `UPDATE database_change_attempts SET state='outcome_unknown',summary='Daemon restarted during execution; inspect target before reconciliation' WHERE state='running'`); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `UPDATE database_change_attempts SET state='cancelled',finished_at=? WHERE state='queued'`, now()); e != nil {
			return e
		}
		result, e := tx.ExecContext(ctx, `UPDATE database_changes SET status=CASE WHEN EXISTS(SELECT 1 FROM database_change_attempts a WHERE a.change_id=database_changes.id AND a.state='outcome_unknown') THEN 'outcome_unknown' WHEN EXISTS(SELECT 1 FROM database_change_attempts a WHERE a.change_id=database_changes.id AND a.state='partially_applied') THEN 'partially_applied' WHEN EXISTS(SELECT 1 FROM database_change_attempts a WHERE a.change_id=database_changes.id AND a.state='succeeded') AND EXISTS(SELECT 1 FROM database_change_attempts a WHERE a.change_id=database_changes.id AND a.state<>'succeeded') THEN 'partially_applied' WHEN EXISTS(SELECT 1 FROM database_change_attempts a WHERE a.change_id=database_changes.id AND a.state='succeeded') THEN 'succeeded' WHEN cancellation_requested=1 THEN 'cancelled' ELSE 'failed' END,updated_at=? WHERE status='running' OR (status='outcome_unknown' AND NOT EXISTS(SELECT 1 FROM database_change_attempts a WHERE a.change_id=database_changes.id AND a.state IN ('outcome_unknown','running')))`, now())
		if e != nil {
			return e
		}
		n, e = result.RowsAffected()
		if e != nil {
			return e
		}
		for _, v := range items {
			if e = event(ctx, tx, v.id, v.revision, "recovered", "system", "system", object("note", "Daemon recovery: unsent work cancelled; potentially sent SQL requires reconciliation")); e != nil {
				return e
			}
		}
		return nil
	})
	return n, db(e)
}
func (r *Repository) History(ctx context.Context, id string) ([]Event, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, `SELECT id,revision,action,actor_id,real_actor_id,data_json,created_at FROM database_change_events WHERE change_id=? ORDER BY created_at,id LIMIT 500`, id)
	if e != nil {
		return nil, db(e)
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var v Event
		var data string
		if e = rows.Scan(&v.ID, &v.Revision, &v.Action, &v.ActorID, &v.RealActorID, &data, &v.CreatedAt); e != nil {
			return nil, db(e)
		}
		v.Data, e = storedValue(data)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, db(rows.Err())
}
