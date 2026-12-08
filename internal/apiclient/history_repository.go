package apiclient

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"strings"
)

type HistoryQuery struct {
	Limit             int64
	Q                 string
	Status            *int64
	RequestID, Source string
}

const historyColumns = "id,workspace_id,method,url,status,duration_ms,request_json,response_json,executed_at"

func scanHistory(row scanner) (HistoryEntry, error) {
	var h HistoryEntry
	var executed string
	var req, resp string
	err := row.Scan(&h.ID, &h.WorkspaceID, &h.Method, &h.URL, &h.Status, &h.DurationMS, &req, &resp, &executed)
	if err == nil {
		h.ExecutedAt, err = chronotime.ParseRFC3339(executed)
	}
	h.Request = decodeValue(req)
	h.Response = decodeValue(resp)
	return h, err
}
func historyPredicate(wid string, f HistoryQuery) (string, []any) {
	predicate := "workspace_id=?"
	args := []any{wid}
	if f.Q != "" {
		like := "%" + strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(f.Q) + "%"
		predicate += " AND (url LIKE ? ESCAPE '\\' OR method LIKE ? ESCAPE '\\')"
		args = append(args, like, like)
	}
	if f.Status != nil {
		predicate += " AND status=?"
		args = append(args, *f.Status)
	}
	if f.RequestID != "" {
		predicate += " AND request_id=?"
		args = append(args, f.RequestID)
	}
	if f.Source != "" {
		predicate += " AND source_kind=?"
		args = append(args, f.Source)
	}
	return predicate, args
}
func (r *Repository) ListHistory(ctx context.Context, wid string, f HistoryQuery) ([]HistoryEntry, error) {
	predicate, args := historyPredicate(wid, f)
	limit := f.Limit
	if limit == 0 {
		limit = 100
	}
	limit = max(1, min(limit, 500))
	args = append(args, limit)
	rows, err := r.store.Reader.QueryContext(ctx, "SELECT "+historyColumns+" FROM api_history WHERE "+predicate+" ORDER BY executed_at DESC,id DESC LIMIT ?", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HistoryEntry{}
	for rows.Next() {
		h, err := scanHistory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
func (r *Repository) GetHistory(ctx context.Context, wid, id string) (HistoryEntry, error) {
	h, e := scanHistory(r.store.Reader.QueryRowContext(ctx, "SELECT "+historyColumns+" FROM api_history WHERE workspace_id=? AND id=?", wid, id))
	if e != nil {
		return h, repoError("api history", e)
	}
	return h, nil
}
func (r *Repository) ClearHistory(ctx context.Context, wid string) error {
	return r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "DELETE FROM api_history WHERE workspace_id=?", wid)
		return e
	})
}

// ListHistorySummaries reads indexed metadata only; response/request payloads are
// intentionally absent from this query, including for very large histories.
func (r *Repository) ListHistorySummaries(ctx context.Context, wid string, f HistoryQuery) ([]HistorySummary, error) {
	predicate, args := historyPredicate(wid, f)
	limit := f.Limit
	if limit == 0 {
		limit = 100
	}
	limit = max(1, min(limit, 500))
	args = append(args, limit)
	rows, err := r.store.Reader.QueryContext(ctx, "SELECT id,workspace_id,method,url,status,duration_ms,executed_at,request_id,CAST(source_kind AS TEXT),source_session_id,source_via FROM api_history WHERE "+predicate+" ORDER BY executed_at DESC,id DESC LIMIT ?", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HistorySummary{}
	for rows.Next() {
		var h HistorySummary
		var executed string
		if err = rows.Scan(&h.ID, &h.WorkspaceID, &h.Method, &h.URL, &h.Status, &h.DurationMS, &executed, &h.RequestID, &h.Source.Kind, &h.Source.SessionID, &h.Source.Via); err != nil {
			return nil, err
		}
		h.ExecutedAt, err = chronotime.ParseRFC3339(executed)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
