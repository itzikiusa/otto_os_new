package retention

import (
	"context"
	"database/sql"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
	"time"
)

const batch = 1000
const batchPause = 25 * time.Millisecond

type Repo struct {
	store *state.Store
	now   func() chronotime.Time
	// Private statement observation mirrors the source pool probe without
	// replacing execution or exposing a production SQL callback API.
	observe func(string)
}
type RetentionRepo = Repo

func New(s *state.Store) *Repo                { return &Repo{store: s, now: chronotime.Now} }
func (r *Repo) UsesStore(s *state.Store) bool { return r != nil && s != nil && r.store == s }
func dbError(what string, e error) error {
	if e == nil {
		return nil
	}
	return core.Error{Kind: core.Internal, Detail: what + ": " + e.Error()}
}
func pause(ctx context.Context) error {
	timer := time.NewTimer(batchPause)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
func (r *Repo) Prune(ctx context.Context, policy Policy) (Report, error) {
	p := policy.Clamped()
	var report Report
	if !p.Enabled {
		return report, nil
	}
	now := r.now()
	days := []int64{p.WorkEventsDays, p.WorkEventsIdleDays, p.MCPAuditDays, p.AuditLogDays, p.ReviewRetryDays, p.NotificationsReadDays, p.NotificationsUnreadDays, p.RunHistoryDays}
	cuts := make([]string, len(days))
	for i, n := range days {
		d, e := chronotime.DeltaDays(n)
		if e == nil {
			var stamp chronotime.Time
			stamp, e = now.CheckedAdd(d.Neg())
			if e == nil {
				cuts[i] = stamp.RFC3339()
			}
		}
		if e != nil {
			return Report{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("retention window of %d days exceeds the supported date range", n)}
		}
	}
	var e error
	if report.WorkEvents, e = r.pruneWorkEvents(ctx, cuts[0], cuts[1], p.WorkEventsKeepPerItem); e != nil {
		return Report{}, e
	}
	for _, v := range []struct {
		table, column string
		target        *uint64
	}{{"mcp_tool_calls", "created_at", &report.MCPToolCalls}, {"mcp_call_log", "created_at", &report.MCPCallLog}, {"audit_log", "ts", &report.AuditLog}} {
		cut := cuts[2]
		if v.table == "audit_log" {
			cut = cuts[3]
		}
		if *v.target, e = r.deleteOlder(ctx, v.table, v.column, cut); e != nil {
			return Report{}, e
		}
	}
	for _, v := range []struct {
		table  string
		target *uint64
	}{{"review_agent_prompts", &report.ReviewAgentPrompts}, {"review_diffs", &report.ReviewDiffs}} {
		q := fmt.Sprintf(`DELETE FROM %s WHERE rowid IN (SELECT a.rowid FROM %s a LEFT JOIN pr_reviews r ON r.id=a.review_id WHERE a.created_at < ? AND(r.id IS NULL OR r.status IN ('done','error','cancelled')) LIMIT %d)`, v.table, v.table, batch)
		if *v.target, e = r.deleteBatched(ctx, q, []any{cuts[4]}, "retention: review artifacts"); e != nil {
			return Report{}, e
		}
	}
	report.Notifications, e = r.deleteBatched(ctx, fmt.Sprintf(`DELETE FROM notifications WHERE rowid IN (SELECT rowid FROM notifications WHERE created_at < ? AND(read=1 OR created_at < ?) LIMIT %d)`, batch), []any{cuts[5], cuts[6]}, "retention: notifications")
	if e != nil {
		return Report{}, e
	}
	capped, e := r.deleteBatched(ctx, fmt.Sprintf(`DELETE FROM notifications WHERE rowid IN (SELECT rowid FROM notifications ORDER BY created_at DESC,id DESC LIMIT %d OFFSET %d)`, batch, p.NotificationsMaxRows), nil, "retention: notifications cap")
	if e != nil {
		return Report{}, e
	}
	report.Notifications += capped
	if p.RoomMessagesKeepPerRoom > 0 {
		report.RoomMessages, e = r.pruneRooms(ctx, p.RoomMessagesKeepPerRoom)
		if e != nil {
			return Report{}, e
		}
	}
	if p.RunHistoryDays > 0 {
		report.RunHistory, e = r.pruneRunHistory(ctx, cuts[7])
		if e != nil {
			return Report{}, e
		}
	}
	return report, nil
}
func (r *Repo) exec(ctx context.Context, q string, args []any, what string) (uint64, error) {
	if r.observe != nil {
		r.observe(q)
	}
	var n int64
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		v, e := tx.ExecContext(ctx, q, args...)
		if e != nil {
			return e
		}
		n, e = v.RowsAffected()
		return e
	})
	return uint64(n), dbError(what, e)
}
func (r *Repo) deleteBatched(ctx context.Context, q string, args []any, what string) (uint64, error) {
	var total uint64
	for {
		n, e := r.exec(ctx, q, args, what)
		if e != nil {
			return 0, e
		}
		total += n
		if n < batch {
			return total, nil
		}
		if e = pause(ctx); e != nil {
			return 0, e
		}
	}
}
func (r *Repo) deleteOlder(ctx context.Context, table, column, cut string) (uint64, error) {
	return r.deleteBatched(ctx, fmt.Sprintf(`DELETE FROM %s WHERE rowid IN (SELECT rowid FROM %s WHERE %s < ? LIMIT %d)`, table, table, column, batch), []any{cut}, "retention prune")
}
func (r *Repo) readIDs(ctx context.Context, q string, args []any, what string) ([]string, error) {
	if r.observe != nil {
		r.observe(q)
	}
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(what, e)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return nil, dbError(what, e)
		}
		ids = append(ids, id)
	}
	return ids, dbError(what, rows.Err())
}
func (r *Repo) pruneWorkEvents(ctx context.Context, cut, idleCut string, keep int64) (uint64, error) {
	items, e := r.readIDs(ctx, `SELECT DISTINCT work_item_id FROM work_events INDEXED BY idx_work_events_ts WHERE ts < ?`, []any{cut}, "retention: work_events scan")
	if e != nil {
		return 0, e
	}
	var total uint64
	for _, item := range items {
		var newest sql.NullString
		if e = r.store.Reader.QueryRowContext(ctx, `SELECT MAX(ts) FROM work_events WHERE work_item_id=?`, item).Scan(&newest); e != nil {
			return 0, dbError("retention: work_events newest", e)
		}
		bound := cut
		if newest.Valid && newest.String >= idleCut {
			var boundary string
			e = r.store.Reader.QueryRowContext(ctx, `SELECT ts FROM work_events WHERE work_item_id=? ORDER BY ts DESC LIMIT 1 OFFSET ?`, item, keep-1).Scan(&boundary)
			if e == sql.ErrNoRows {
				continue
			}
			if e != nil {
				return 0, dbError("retention: work_events boundary", e)
			}
			if boundary < bound {
				bound = boundary
			}
		}
		n, e := r.deleteBatched(ctx, fmt.Sprintf(`DELETE FROM work_events WHERE rowid IN (SELECT rowid FROM work_events WHERE work_item_id=? AND ts < ? LIMIT %d)`, batch), []any{item, bound}, "retention: work_events prune")
		if e != nil {
			return 0, e
		}
		total += n
	}
	return total, nil
}
func (r *Repo) pruneRooms(ctx context.Context, keep int64) (uint64, error) {
	rooms, e := r.readIDs(ctx, `SELECT id FROM agent_rooms WHERE message_count > ?`, []any{keep}, "retention: room candidates")
	if e != nil {
		return 0, e
	}
	var total uint64
	for _, room := range rooms {
		n, e := r.deleteBatched(ctx, fmt.Sprintf(`DELETE FROM agent_room_messages WHERE rowid IN (SELECT rowid FROM agent_room_messages WHERE room_id=? ORDER BY rowid DESC LIMIT %d OFFSET %d)`, batch, keep), []any{room}, "retention: room messages")
		if e != nil {
			return 0, e
		}
		total += n
		if _, e = r.exec(ctx, `UPDATE agent_rooms SET message_count=(SELECT COUNT(*) FROM agent_room_messages m WHERE m.room_id=agent_rooms.id) WHERE id=?`, []any{room}, "retention: room message count"); e != nil {
			return 0, e
		}
	}
	return total, nil
}
