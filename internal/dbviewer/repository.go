package dbviewer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
)

type Repository struct{ pool *state.Store }

func NewRepository(pool *state.Store) *Repository { return &Repository{pool: pool} }
func (r *Repository) Pool() *state.Store          { return r.pool }
func repositoryError(label string, e error) error {
	if e == nil {
		return nil
	}
	var existing core.Error
	if errors.As(e, &existing) {
		return e
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func repositoryTime(s string) (chronotime.Time, error) {
	v, e := chronotime.ParseRFC3339(s)
	if e != nil {
		return v, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", s, e)}
	}
	return v, nil
}
func repositoryNow() string { return chronotime.Now().RFC3339() }

type rowScanner interface{ Scan(...any) error }

func scanSaved(row rowScanner) (v SavedQuery, err error) {
	var created string
	if err = row.Scan(&v.ID, &v.WorkspaceID, &v.ConnectionID, &v.Name, &v.Statement, &v.CreatedBy, &created); err != nil {
		return
	}
	v.CreatedAt, err = repositoryTime(created)
	return
}

const savedColumns = `id,workspace_id,connection_id,name,statement,created_by,created_at`

func (r *Repository) CreateSaved(ctx context.Context, q NewSavedQuery) (SavedQuery, error) {
	id := core.NewID()
	_, e := r.pool.Writer.ExecContext(ctx, `INSERT INTO db_saved_queries(id,workspace_id,connection_id,name,statement,created_by,created_at)VALUES(?,?,?,?,?,?,?)`, id, q.WorkspaceID, q.ConnectionID, q.Name, q.Statement, q.CreatedBy, repositoryNow())
	if e != nil {
		return SavedQuery{}, repositoryError("create saved query", e)
	}
	return r.GetSaved(ctx, id)
}
func (r *Repository) GetSaved(ctx context.Context, id string) (SavedQuery, error) {
	v, e := scanSaved(r.pool.Reader.QueryRowContext(ctx, `SELECT `+savedColumns+` FROM db_saved_queries WHERE id=?`, id))
	return v, repositoryError("get saved query", e)
}
func (r *Repository) UpdateSaved(ctx context.Context, id string, name, statement *string) (SavedQuery, error) {
	_, e := r.pool.Writer.ExecContext(ctx, `UPDATE db_saved_queries SET name=COALESCE(?,name),statement=COALESCE(?,statement) WHERE id=?`, name, statement, id)
	if e != nil {
		return SavedQuery{}, repositoryError("update saved query", e)
	}
	return r.GetSaved(ctx, id)
}
func (r *Repository) DeleteSaved(ctx context.Context, id string) error {
	_, e := r.pool.Writer.ExecContext(ctx, `DELETE FROM db_saved_queries WHERE id=?`, id)
	return repositoryError("delete saved query", e)
}
func (r *Repository) ListSaved(ctx context.Context, ws string) ([]SavedQuery, error) {
	return r.listSaved(ctx, `workspace_id=?`, []any{ws}, "list saved queries")
}
func (r *Repository) ListSavedForUser(ctx context.Context, ws, user string) ([]SavedQuery, error) {
	return r.listSaved(ctx, `workspace_id=? AND created_by=?`, []any{ws, user}, "list saved queries for user")
}
func (r *Repository) listSaved(ctx context.Context, where string, args []any, label string) ([]SavedQuery, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, `SELECT `+savedColumns+` FROM db_saved_queries WHERE `+where+` ORDER BY created_at DESC`, args...)
	if e != nil {
		return nil, repositoryError(label, e)
	}
	defer rows.Close()
	out := []SavedQuery{}
	for rows.Next() {
		v, e := scanSaved(rows)
		if e != nil {
			return nil, repositoryError(label, e)
		}
		out = append(out, v)
	}
	return out, repositoryError(label, rows.Err())
}

func (r *Repository) AddHistory(ctx context.Context, connection, user, statement string, ok bool, durationMS, rowCount int64, detail *string) error {
	_, e := r.pool.Writer.ExecContext(ctx, `INSERT INTO db_query_history(id,connection_id,user_id,statement,ok,duration_ms,row_count,error,created_at)VALUES(?,?,?,?,?,?,?,?,?)`, core.NewID(), connection, user, statement, ok, durationMS, rowCount, detail, repositoryNow())
	return repositoryError("add history", e)
}

// Clipping happens inside SQLite so even multi-megabyte imports never leave
// SQLite in a sidebar LIST. SQL length/substr count Unicode characters.
const historyListColumns = `id,connection_id,ok,duration_ms,row_count,error,user_id,created_at,substr(statement,1,16384),length(statement)`
const historyFullColumns = `id,connection_id,ok,duration_ms,row_count,error,user_id,created_at,statement`

func scanHistory(row rowScanner, preview bool) (v HistoryEntry, err error) {
	var created string
	var ok int64
	var length int64
	dest := []any{&v.ID, &v.ConnectionID, &ok, &v.DurationMS, &v.RowCount, &v.Error, &v.UserID, &created, &v.Statement}
	if preview {
		dest = append(dest, &length)
	}
	if err = row.Scan(dest...); err != nil {
		return
	}
	v.OK = ok != 0
	if preview && length > HistoryPreviewChars {
		v.StatementLen = &length
	}
	v.CreatedAt, err = repositoryTime(created)
	return
}
func (r *Repository) GetHistory(ctx context.Context, id string) (HistoryEntry, error) {
	v, e := scanHistory(r.pool.Reader.QueryRowContext(ctx, `SELECT `+historyFullColumns+` FROM db_query_history WHERE id=?`, id), false)
	if errors.Is(e, sql.ErrNoRows) {
		return v, core.Error{Kind: core.NotFound, Detail: "history entry " + id}
	}
	return v, repositoryError("get history", e)
}
func (r *Repository) ListHistory(ctx context.Context, connection string, limit int64) ([]HistoryEntry, error) {
	return r.listHistory(ctx, `connection_id=?`, []any{connection, limit}, "list history")
}
func (r *Repository) ListHistoryForUser(ctx context.Context, connection, user string, limit int64) ([]HistoryEntry, error) {
	return r.listHistory(ctx, `connection_id=? AND user_id=?`, []any{connection, user, limit}, "list history for user")
}
func (r *Repository) listHistory(ctx context.Context, where string, args []any, label string) ([]HistoryEntry, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, `SELECT `+historyListColumns+` FROM db_query_history WHERE `+where+` ORDER BY created_at DESC LIMIT ?`, args...)
	if e != nil {
		return nil, repositoryError(label, e)
	}
	defer rows.Close()
	out := []HistoryEntry{}
	for rows.Next() {
		v, e := scanHistory(rows, true)
		if e != nil {
			return nil, repositoryError(label, e)
		}
		out = append(out, v)
	}
	return out, repositoryError(label, rows.Err())
}

func (r *Repository) ListMergedHistory(ctx context.Context, connIDs []string, userID string, isRoot bool, search, beforeCreatedAt, beforeID *string, limit int64) ([]HistoryEntry, bool, error) {
	if len(connIDs) == 0 {
		return []HistoryEntry{}, false, nil
	}
	limit = max(1, min(200, limit))
	placeholders := make([]string, len(connIDs))
	args := make([]any, 0, len(connIDs)+7)
	for i := range connIDs {
		placeholders[i] = "?"
		args = append(args, connIDs[i])
	}
	var query strings.Builder
	query.WriteString(`SELECT `)
	query.WriteString(historyListColumns)
	query.WriteString(` FROM db_query_history WHERE connection_id IN (`)
	query.WriteString(strings.Join(placeholders, ", "))
	query.WriteString(`)`)
	if !isRoot {
		query.WriteString(` AND user_id = ?`)
		args = append(args, userID)
	}
	if search != nil {
		if trimmed := strings.ToLower(strings.TrimSpace(*search)); trimmed != "" {
			query.WriteString(` AND (instr(lower(statement), ?) > 0 OR instr(lower(coalesce(error, '')), ?) > 0)`)
			args = append(args, trimmed, trimmed)
		}
	}
	if beforeCreatedAt != nil && beforeID != nil {
		ts := strings.TrimSpace(*beforeCreatedAt)
		id := strings.TrimSpace(*beforeID)
		if ts != "" && id != "" {
			query.WriteString(` AND (created_at < ? OR (created_at = ? AND id < ?))`)
			args = append(args, ts, ts, id)
		}
	}
	query.WriteString(` ORDER BY created_at DESC, id DESC LIMIT ?`)
	args = append(args, limit+1)
	rows, e := r.pool.Reader.QueryContext(ctx, query.String(), args...)
	if e != nil {
		return nil, false, repositoryError("list merged history", e)
	}
	defer rows.Close()
	out := make([]HistoryEntry, 0, int(limit)+1)
	for rows.Next() {
		v, e := scanHistory(rows, true)
		if e != nil {
			return nil, false, repositoryError("list merged history", e)
		}
		out = append(out, v)
	}
	if e := rows.Err(); e != nil {
		return nil, false, repositoryError("list merged history", e)
	}
	hasMore := int64(len(out)) > limit
	if hasMore {
		out = out[:limit]
	}
	return out, hasMore, nil
}
