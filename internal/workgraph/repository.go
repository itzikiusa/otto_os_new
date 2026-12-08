package workgraph

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"otto/internal/core"

	"otto/internal/state"
)

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}
type Repo struct {
	store  *state.Store
	reader queryer
}

func NewRepo(store *state.Store) *Repo { return &Repo{store: store, reader: store.Reader} }
func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	var typed core.Error
	if errors.As(e, &typed) {
		return e
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return internal(label + ": " + e.Error())
}
func (r *Repo) write(ctx context.Context, label, q string, args ...any) (sql.Result, error) {
	var result sql.Result
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error { var e error; result, e = tx.ExecContext(ctx, q, args...); return e })
	return result, dbError(label, e)
}
func readList[T any](ctx context.Context, r *Repo, label, q string, scan func(scanner) (T, error), args ...any) ([]T, error) {
	rows, e := r.reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, e := scan(rows)
		if e != nil {
			return nil, dbError(label, e)
		}
		out = append(out, v)
	}
	return out, dbError(label, rows.Err())
}
func payloadText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "null"
	}
	v, e := materializeValue(raw)
	if e != nil {
		return "{}"
	}
	return string(v)
}

const itemColumns = "id,workspace_id,kind,source_id,title,goal,status,owner,owner_kind,repo_id,branch,cost_so_far,risk_level,result_summary,context_summary,started_by_id,last_event_at,created_at,updated_at"
const eventColumns = "id,work_item_id,workspace_id,ts,actor,event_type,payload_json,created_at"
const artifactColumns = "id,work_item_id,workspace_id,kind,title,\"ref\",payload_json,created_at"
const approvalColumns = "id,work_item_id,workspace_id,status,reason,requested_by,requested_at,decided_by,decided_at,decision_note"
