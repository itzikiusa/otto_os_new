package improve

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/state"
	"strings"
	"time"
)

type repository struct{ store *state.Store }
type evidenceClaim struct{ token, checkpoint string }

func dbError(op string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: op}
	}
	return internalError(op + ": " + err.Error())
}
func timestamp() string { return chronotime.Now().RFC3339() }
func (r repository) claimEvidence(ctx context.Context, source string) (*evidenceClaim, error) {
	token := core.NewID()
	now := time.Now().UTC()
	t, _ := chronotime.FromTime(now)
	until, _ := chronotime.FromTime(now.Add(30 * time.Minute))
	var checkpoint string
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `INSERT INTO learning_checkpoints(source,lease_token,lease_until,updated_at) VALUES(?,?,?,?) ON CONFLICT(source) DO UPDATE SET lease_token=excluded.lease_token,lease_until=excluded.lease_until,updated_at=excluded.updated_at WHERE learning_checkpoints.lease_until IS NULL OR learning_checkpoints.lease_until < ? RETURNING checkpoint_json`, source, token, until.RFC3339(), t.RFC3339(), t.RFC3339()).Scan(&checkpoint)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, dbError("learning checkpoint", err)
	}
	if _, err := serdejson.ParseValue([]byte(checkpoint)); err != nil {
		checkpoint = "null"
	}
	return &evidenceClaim{token, checkpoint}, nil
}
func (r repository) finishEvidence(ctx context.Context, source, token string, checkpoint *string) error {
	return r.write(ctx, "learning checkpoint", `UPDATE learning_checkpoints SET checkpoint_json=COALESCE(?,checkpoint_json),lease_token=NULL,lease_until=NULL,updated_at=? WHERE source=? AND lease_token=?`, checkpoint, timestamp(), source, token)
}
func (r repository) write(ctx context.Context, op, q string, args ...any) error {
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, q, args...); return err })
	if err != nil {
		return dbError(op, err)
	}
	return nil
}

type run struct {
	ID, WorkspaceID, Trigger, Status, Summary string
	SessionsReviewed, Applied, Pending        int64
	Error                                     *string
	StartedAt                                 chronotime.Time
	FinishedAt                                *chronotime.Time
}
type scanner interface{ Scan(...any) error }

const runProjection = "id,workspace_id,trigger,status,summary,sessions_reviewed,applied,pending,error,started_at,finished_at"

func scanRun(row scanner, op string) (run, error) {
	var v run
	var started string
	var finished *string
	if err := row.Scan(&v.ID, &v.WorkspaceID, &v.Trigger, &v.Status, &v.Summary, &v.SessionsReviewed, &v.Applied, &v.Pending, &v.Error, &started, &finished); err != nil {
		return v, dbError(op, err)
	}
	if !oneOf(v.Trigger, "scheduled", "manual", "live") {
		return v, internalError("bad trigger")
	}
	if !oneOf(v.Status, "running", "done", "skipped", "failed") {
		return v, internalError("bad run status")
	}
	var err error
	v.StartedAt, err = parseTimestamp(started)
	if err != nil {
		return v, err
	}
	if finished != nil {
		t, err := parseTimestamp(*finished)
		if err != nil {
			return v, err
		}
		v.FinishedAt = &t
	}
	return v, nil
}
func oneOf(s string, values ...string) bool {
	for _, v := range values {
		if s == v {
			return true
		}
	}
	return false
}
func parseTimestamp(s string) (chronotime.Time, error) {
	t, err := chronotime.ParseRFC3339(s)
	if err != nil {
		return t, internalError(fmt.Sprintf("bad timestamp '%s': %v", s, err))
	}
	return t, nil
}
func (r repository) createRun(ctx context.Context, workspace string) (run, error) {
	return r.createRunForTrigger(ctx, workspace, TriggerLive)
}
func (r repository) createRunForTrigger(ctx context.Context, workspace string, trigger Trigger) (run, error) {
	var v run
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var busy bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM improvement_runs WHERE workspace_id=? AND status='running')", workspace).Scan(&busy); err != nil {
			return dbError("check improvement admission", err)
		}
		if busy {
			return core.Error{Kind: core.Conflict, Detail: "an improvement run is already in progress"}
		}
		id := core.NewID()
		if _, err := tx.ExecContext(ctx, "INSERT INTO improvement_runs(id,workspace_id,trigger,status,started_at) VALUES(?,?,?,'running',?)", id, workspace, string(trigger), timestamp()); err != nil {
			return dbError("create run", err)
		}
		var err error
		v, err = scanRun(tx.QueryRowContext(ctx, "SELECT "+runProjection+" FROM improvement_runs WHERE id=?", id), "created run")
		return err
	})
	if err != nil {
		return v, err
	}
	return v, nil
}
func (r repository) getRun(ctx context.Context, id string) (run, error) {
	return scanRun(r.store.Reader.QueryRowContext(ctx, "SELECT "+runProjection+" FROM improvement_runs WHERE id=?", id), "run")
}
func (r repository) finishRun(ctx context.Context, id, status, summary string, sessions, applied, pending int64, runError *string) error {
	return r.write(ctx, "finish run", `UPDATE improvement_runs SET status=?,summary=?,sessions_reviewed=?,applied=?,pending=?,error=?,finished_at=? WHERE id=?`, status, summary, sessions, applied, pending, runError, timestamp(), id)
}

type editRow struct {
	ID, RunID, WorkspaceID, Target, TargetRef, TargetPath, Kind, Risk, Status, Rationale string
	Evidence                                                                             []string
	BeforeContent                                                                        *string
	AfterContent                                                                         string
	AppliedAt                                                                            *chronotime.Time
	Actor                                                                                *string
	CreatedAt                                                                            chronotime.Time
}

const editColumns = "id,run_id,workspace_id,target,target_ref,target_path,kind,risk,status,rationale,evidence_json,before_content,after_content,applied_at,actor,created_at"

func scanEdit(row scanner, op string) (editRow, error) {
	var v editRow
	var evidence, created string
	var applied *string
	if err := row.Scan(&v.ID, &v.RunID, &v.WorkspaceID, &v.Target, &v.TargetRef, &v.TargetPath, &v.Kind, &v.Risk, &v.Status, &v.Rationale, &evidence, &v.BeforeContent, &v.AfterContent, &applied, &v.Actor, &created); err != nil {
		return v, dbError(op, err)
	}
	for _, pair := range [][2]string{{v.Target, "target"}, {v.Kind, "kind"}, {v.Risk, "risk"}, {v.Status, "edit status"}} {
		valid := false
		switch pair[1] {
		case "target":
			valid = oneOf(pair[0], "skill", "memory")
		case "kind":
			valid = oneOf(pair[0], "add", "modify", "remove")
		case "risk":
			valid = oneOf(pair[0], "low", "structural")
		case "edit status":
			valid = oneOf(pair[0], "pending", "applied", "rejected", "rolled_back", "conflict")
		}
		if !valid {
			return v, internalError("bad " + pair[1])
		}
	}
	v.Evidence = []string{}
	if _, err := serdejson.ParseField([]byte(evidence), serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}}); err == nil {
		var values []string
		if err := json.Unmarshal([]byte(evidence), &values); err == nil && values != nil {
			v.Evidence = values
		}
	}
	if applied != nil {
		t, err := parseTimestamp(*applied)
		if err != nil {
			return v, err
		}
		v.AppliedAt = &t
	}
	var err error
	v.CreatedAt, err = parseTimestamp(created)
	if err != nil {
		return v, err
	}

	return v, nil
}
func (r repository) createEdit(ctx context.Context, workspace, runID, path, status string, e ProposedEdit, before *string) error {
	_, err := r.createEditRow(ctx, workspace, runID, path, status, e, before)
	return err
}
func (r repository) createEditRow(ctx context.Context, workspace, runID, path, status string, e ProposedEdit, before *string) (editRow, error) {
	id, now := core.NewID(), timestamp()
	var applied, actor *string
	if status == "applied" {
		applied = &now
		a := "system"
		actor = &a
	}
	evidence := e.Evidence
	if evidence == nil {
		evidence = []string{}
	}
	raw, _ := json.Marshal(evidence)
	if err := r.write(ctx, "create edit", `INSERT INTO improvement_edits (`+editColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, runID, workspace, string(e.TargetType), e.TargetRef, path, string(e.Kind), string(e.Risk), status, e.Rationale, string(raw), before, e.Patch.After, applied, actor, now); err != nil {
		return editRow{}, err
	}
	return scanEdit(r.store.Reader.QueryRowContext(ctx, "SELECT "+editColumns+" FROM improvement_edits WHERE id=?", id), "edit")
}
func (r repository) listEdits(ctx context.Context, runID string) ([]editRow, error) {
	rows, err := r.store.Reader.QueryContext(ctx, "SELECT "+editColumns+" FROM improvement_edits WHERE run_id=? ORDER BY created_at", runID)
	if err != nil {
		return nil, dbError("edits", err)
	}
	defer rows.Close()
	var out []editRow
	for rows.Next() {
		e, err := scanEdit(rows, "edits")
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError("edits", err)
	}
	return out, nil
}
func (r repository) checkpointDone(c string) bool {
	var value string
	return json.Unmarshal([]byte(strings.TrimSpace(c)), &value) == nil && value == "done"
}
