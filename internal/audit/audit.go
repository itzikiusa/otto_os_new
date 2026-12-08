// Package audit owns an append-only security ledger. It intentionally exposes
// no update or delete method. Best-effort failure handling belongs to callers.
package audit

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/state"
)

type AuditEntry struct {
	ID     string           `json:"id"`
	TS     chronotime.Time  `json:"ts"`
	UserID *string          `json:"user_id"`
	Action string           `json:"action"`
	Target *string          `json:"target"`
	Detail *json.RawMessage `json:"detail"`
	IP     *string          `json:"ip"`
}
type NewAuditEntry struct {
	UserID *string
	Action string
	Target *string
	Detail *json.RawMessage
	IP     *string
}
type AuditLogQuery struct {
	From   *chronotime.Time `json:"from"`
	To     *chronotime.Time `json:"to"`
	Action *string          `json:"action"`
	UserID *string          `json:"user_id"`
	Limit  *int64           `json:"limit"`
	Offset *int64           `json:"offset"`
}
type AuditRepo struct{ pool *state.Store }

func New(pool *state.Store) *AuditRepo { return &AuditRepo{pool: pool} }
func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func fmtTime(t chronotime.Time) string { return t.RFC3339() }

func jsonError(label string, raw []byte) error {
	_, e := serdejson.ParseValue(raw)
	if e == nil {
		return nil
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}

func (r *AuditRepo) Insert(ctx context.Context, input NewAuditEntry) (AuditEntry, error) {
	id := core.NewID()
	ts := fmtTime(chronotime.Now())
	var detail any
	if input.Detail != nil {
		v := *input.Detail
		if v == nil {
			v = json.RawMessage("null")
		}
		var b bytes.Buffer
		if e := json.Compact(&b, v); e != nil {
			return AuditEntry{}, core.Error{Kind: core.Internal, Detail: "encode audit detail: " + e.Error()}
		}
		detail = b.String()
	}
	e := r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO audit_log (id, ts, user_id, action, target, detail, ip) VALUES (?, ?, ?, ?, ?, ?, ?)`, id, ts, input.UserID, input.Action, input.Target, detail, input.IP)
		return e
	})
	if e != nil {
		return AuditEntry{}, dbError("insert audit entry", e)
	}
	return r.Get(ctx, id)
}

type scanner interface{ Scan(...any) error }

func nullable(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}
func rowEntry(row scanner, label string) (AuditEntry, error) {
	var c AuditEntry
	var ts string
	var user, target, detail, ip sql.NullString
	if e := row.Scan(&c.ID, &ts, &user, &c.Action, &target, &detail, &ip); e != nil {
		return AuditEntry{}, dbError(label, e)
	}
	if detail.Valid {
		raw := json.RawMessage(detail.String)
		if e := jsonError("bad audit detail", raw); e != nil {
			return AuditEntry{}, e
		}
		c.Detail = &raw
	}
	parsed, e := chronotime.ParseRFC3339(ts)
	if e != nil {
		return AuditEntry{}, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", ts, e)}
	}
	c.TS = parsed
	c.UserID = nullable(user)
	c.Target = nullable(target)
	c.IP = nullable(ip)
	return c, nil
}

// Explicit column selection preserves the source row-name mapping even if a
// compatible schema appends columns or has a different physical column order.
const columns = "id, ts, user_id, action, target, detail, ip"

func (r *AuditRepo) Get(ctx context.Context, id string) (AuditEntry, error) {
	return rowEntry(r.pool.Reader.QueryRowContext(ctx, "SELECT "+columns+" FROM audit_log WHERE id = ?", id), "audit entry")
}
func filters(q AuditLogQuery) (string, []any) {
	sql := " WHERE 1=1"
	args := make([]any, 0, 4)
	if q.From != nil {
		sql += " AND ts >= ?"
		args = append(args, fmtTime(*q.From))
	}
	if q.To != nil {
		sql += " AND ts <= ?"
		args = append(args, fmtTime(*q.To))
	}
	if q.Action != nil {
		sql += " AND action = ?"
		args = append(args, *q.Action)
	}
	if q.UserID != nil {
		sql += " AND user_id = ?"
		args = append(args, *q.UserID)
	}
	return sql, args
}
func (r *AuditRepo) List(ctx context.Context, q AuditLogQuery) ([]AuditEntry, error) {
	limit := int64(100)
	if q.Limit != nil {
		limit = *q.Limit
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	offset := int64(0)
	if q.Offset != nil && *q.Offset > 0 {
		offset = *q.Offset
	}
	where, args := filters(q)
	args = append(args, limit, offset)
	rows, e := r.pool.Reader.QueryContext(ctx, "SELECT "+columns+" FROM audit_log"+where+" ORDER BY ts DESC, id DESC LIMIT ? OFFSET ?", args...)
	if e != nil {
		return nil, dbError("list audit log", e)
	}
	defer rows.Close()
	out := make([]AuditEntry, 0)
	for rows.Next() {
		v, e := rowEntry(rows, "list audit log")
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("list audit log", e)
	}
	return out, nil
}
func (r *AuditRepo) Count(ctx context.Context, q AuditLogQuery) (int64, error) {
	where, args := filters(q)
	var n int64
	e := r.pool.Reader.QueryRowContext(ctx, "SELECT COUNT(*) AS n FROM audit_log"+where, args...).Scan(&n)
	return n, dbError("count audit log", e)
}
