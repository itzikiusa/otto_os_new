package notifications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/state"
	"strings"
	"unicode/utf8"
)

type Repo struct{ store *state.Store }

func New(s *state.Store) (*Repo, error) {
	if s == nil || s.Reader == nil || s.Writer == nil {
		return nil, fmt.Errorf("notifications: state store is required")
	}
	return &Repo{s}, nil
}
func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func internal(label string, e error) error {
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}

// SQLx String requires TEXT storage and valid UTF-8, including nullable fields.
type text struct {
	value    *string
	optional **string
}

func (t text) Scan(v any) error {
	if v == nil && t.optional != nil {
		*t.optional = nil
		return nil
	}
	s, ok := v.(string)
	if !ok || !utf8.ValidString(s) {
		return fmt.Errorf("invalid SQLite String %T", v)
	}
	if t.optional != nil {
		*t.optional = &s
	} else {
		*t.value = s
	}
	return nil
}

// SQLx i64 checks the SQLite storage type before decoding; database/sql would
// otherwise coerce numeric BLOB/text values into integers.
type integer struct{ value *int64 }

func (i integer) Scan(v any) error {
	n, ok := v.(int64)
	if !ok {
		return fmt.Errorf("invalid SQLite i64 %T", v)
	}
	*i.value = n
	return nil
}

type scanner interface{ Scan(...any) error }

const columns = "id,created_at,read,kind,severity,title,body,source_key,action_json"

func scanNotice(row scanner) (Notice, error) {
	var n Notice
	var stamp, kind, severity string
	var read int64
	var action *string
	e := row.Scan(text{value: &n.ID}, text{value: &stamp}, integer{value: &read}, text{value: &kind}, text{value: &severity}, text{value: &n.Title}, text{value: &n.Body}, text{optional: &n.SourceKey}, text{optional: &action})
	if e != nil {
		return n, e
	}
	// Source row_to_notice parses the buffered action before timestamp/enums.
	if action != nil {
		v, e := decodeAction([]byte(*action))
		if e != nil {
			return n, internal("bad notice action", e)
		}
		n.Action = &v
	}
	n.CreatedAt, e = chronotime.ParseRFC3339(stamp)
	if e != nil {
		return n, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %s", stamp, e)}
	}
	n.Read = read != 0
	switch events.NoticeKind(kind) {
	case events.NoticeKindCredential, events.NoticeKindSession, events.NoticeKindSystem:
		n.Kind = events.NoticeKind(kind)
	default:
		return n, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad notice kind '%s'", kind)}
	}
	switch events.NoticeSeverity(severity) {
	case events.NoticeSeverityInfo, events.NoticeSeverityWarn, events.NoticeSeverityError:
		n.Severity = events.NoticeSeverity(severity)
	default:
		return n, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad notice severity '%s'", severity)}
	}
	return n, nil
}
func (r *Repo) Create(ctx context.Context, n NewNotice) (Notice, error) {
	now := chronotime.Now().RFC3339()
	var action any
	if n.Action != nil {
		b, e := json.Marshal(n.Action)
		if e != nil {
			return Notice{}, internal("encode notice action", e)
		}
		action = string(b)
	}
	// Invalid enum values cannot be constructed in Rust; reject Go casts before IO.
	if _, e := json.Marshal(n.Kind); e != nil {
		return Notice{}, e
	}
	if _, e := json.Marshal(n.Severity); e != nil {
		return Notice{}, e
	}
	var id string
	found := false
	stage := "notification begin"
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if n.SourceKey != nil {
			stage = "notification dedupe"
			e := tx.QueryRowContext(ctx, "SELECT id FROM notifications WHERE source_key = ? AND user_id IS ?", *n.SourceKey, n.UserID).Scan(text{value: &id})
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return dbError(stage, e)
			}
			found = e == nil
		}
		if found {
			stage = "refresh notification"
			_, e := tx.ExecContext(ctx, "UPDATE notifications SET created_at = ?, read = 0, kind = ?, severity = ?, title = ?, body = ?, action_json = ? WHERE id = ?", now, string(n.Kind), string(n.Severity), n.Title, n.Body, action, id)
			if e != nil {
				return dbError(stage, e)
			}
			stage = "refresh notification commit"
			return nil
		}
		id = core.NewID()
		stage = "create notification"
		_, e := tx.ExecContext(ctx, "INSERT INTO notifications (id,created_at,read,kind,severity,title,body,source_key,action_json,user_id) VALUES (?,?,0,?,?,?,?,?,?,?)", id, now, string(n.Kind), string(n.Severity), n.Title, n.Body, n.SourceKey, action, n.UserID)
		if e != nil {
			return dbError(stage, e)
		}
		stage = "create notification commit"
		return nil
	})
	if e != nil {
		var ce core.Error
		if errors.As(e, &ce) {
			return Notice{}, e
		}
		return Notice{}, dbError(stage, e)
	}
	return r.Get(ctx, id)
}
func (r *Repo) Get(ctx context.Context, id string) (Notice, error) {
	v, e := scanNotice(r.store.Reader.QueryRowContext(ctx, "SELECT "+columns+" FROM notifications WHERE id = ?", id))
	var ce core.Error
	if errors.As(e, &ce) {
		return v, e
	}
	return v, dbError("notification", e)
}

const userList = "SELECT " + columns + " FROM (SELECT * FROM notifications WHERE user_id IS NULL ORDER BY created_at DESC, id DESC LIMIT ?) UNION ALL SELECT " + columns + " FROM (SELECT * FROM notifications WHERE user_id = ? ORDER BY created_at DESC, id DESC LIMIT ?) ORDER BY created_at DESC, id DESC LIMIT ?"

func (r *Repo) List(ctx context.Context, limit int64, a Access) ([]Notice, error) {
	q := "SELECT " + columns + " FROM notifications ORDER BY created_at DESC, id DESC LIMIT ?"
	args := []any{limit}
	if a.UserID != nil {
		q = userList
		args = []any{limit, *a.UserID, limit, limit}
	}
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError("notifications", e)
	}
	defer rows.Close()
	out := []Notice{}
	for rows.Next() {
		n, e := scanNotice(rows)
		if e != nil {
			var ce core.Error
			if errors.As(e, &ce) {
				return nil, e
			}
			return nil, dbError("notifications", e)
		}
		out = append(out, n)
	}
	return out, dbError("notifications", rows.Err())
}
func (r *Repo) UnreadCount(ctx context.Context, a Access) (int64, error) {
	q := "SELECT COUNT(*) FROM notifications WHERE read = 0"
	args := []any{}
	if a.UserID != nil {
		q += " AND user_id = ?"
		args = append(args, *a.UserID)
	}
	var n int64
	e := r.store.Reader.QueryRowContext(ctx, q, args...).Scan(&n)
	return n, dbError("unread count", e)
}
func (r *Repo) mutate(ctx context.Context, label, q string, args []any, a Access) error {
	if a.UserID != nil {
		q += " AND user_id = ?"
		args = append(args, *a.UserID)
	}
	return dbError(label, r.store.WithWrite(ctx, func(tx *sql.Tx) error { _, e := tx.ExecContext(ctx, q, args...); return e }))
}
func (r *Repo) MarkRead(ctx context.Context, id string, a Access) error {
	return r.mutate(ctx, "mark notification read", "UPDATE notifications SET read = 1 WHERE id = ?", []any{id}, a)
}
func (r *Repo) MarkAllRead(ctx context.Context, a Access) error {
	return r.mutate(ctx, "mark all notifications read", "UPDATE notifications SET read = 1 WHERE read = 0", nil, a)
}
func (r *Repo) Dismiss(ctx context.Context, id string, a Access) error {
	return r.mutate(ctx, "dismiss notification", "DELETE FROM notifications WHERE id = ?", []any{id}, a)
}
func (r *Repo) Clear(ctx context.Context, a Access) error {
	q := "DELETE FROM notifications"
	var args []any
	if a.UserID != nil {
		q += " WHERE user_id = ?"
		args = append(args, *a.UserID)
	}
	return dbError("clear notifications", r.store.WithWrite(ctx, func(tx *sql.Tx) error { _, e := tx.ExecContext(ctx, q, args...); return e }))
}
func (r *Repo) many(ctx context.Context, head, label string, ids []string, a Access) (uint64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	q := head + " id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + ")"
	if a.UserID != nil {
		q += " AND user_id = ?"
		args = append(args, *a.UserID)
	}
	var n int64
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, q, args...)
		if e != nil {
			return e
		}
		n, e = res.RowsAffected()
		return e
	})
	return uint64(n), dbError(label, e)
}
func (r *Repo) MarkManyRead(ctx context.Context, ids []string, a Access) (uint64, error) {
	return r.many(ctx, "UPDATE notifications SET read = 1 WHERE read = 0 AND", "mark notifications read", ids, a)
}
func (r *Repo) DismissMany(ctx context.Context, ids []string, a Access) (uint64, error) {
	return r.many(ctx, "DELETE FROM notifications WHERE", "dismiss notifications", ids, a)
}
func (r *Repo) GetSettings(ctx context.Context) (NotificationSettings, error) {
	var raw string
	e := r.store.Reader.QueryRowContext(ctx, "SELECT settings_json FROM notification_settings WHERE id = 1").Scan(text{value: &raw})
	if errors.Is(e, sql.ErrNoRows) {
		return DefaultSettings(), nil
	}
	if e != nil {
		return NotificationSettings{}, dbError("notification settings", e)
	}
	var v NotificationSettings
	if e = v.UnmarshalJSON([]byte(raw)); e != nil {
		return v, internal("bad notification settings", e)
	}
	return v, nil
}
func (r *Repo) PutSettings(ctx context.Context, v NotificationSettings) (NotificationSettings, error) {
	raw, e := json.Marshal(v)
	if e != nil {
		return v, internal("encode notification settings", e)
	}
	e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "INSERT INTO notification_settings (id,settings_json) VALUES (1,?) ON CONFLICT (id) DO UPDATE SET settings_json = excluded.settings_json", string(raw))
		return e
	})
	if e != nil {
		return v, dbError("put notification settings", e)
	}
	return r.GetSettings(ctx)
}
