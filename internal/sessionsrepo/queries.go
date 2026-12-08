package sessionsrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"otto/internal/chronotime"
	"otto/internal/sessionmodel"
)

func foregroundAgent(q *strings.Builder, args *[]any) {
	q.WriteString("(source IS NULL OR source NOT IN (")
	for i, source := range sessionmodel.BackgroundSources() {
		if i > 0 {
			q.WriteString(",")
		}
		q.WriteString("?")
		*args = append(*args, source)
	}
	q.WriteString("))")
}
func listQuery(prefix string, scopes []Scope, filter ListFilter) (string, []any) {
	var q strings.Builder
	var args []any
	q.WriteString(prefix)
	if filter.Limit != nil {
		q.WriteString("SELECT * FROM (")
	}
	q.WriteString("SELECT " + sessionColumns + " FROM sessions WHERE (")
	for i, scope := range scopes {
		if i > 0 {
			q.WriteString(" OR ")
		}
		q.WriteString("(workspace_id=?")
		args = append(args, scope.WorkspaceID)
		if scope.Owner != nil {
			q.WriteString(" AND created_by=?")
			args = append(args, *scope.Owner)
		}
		q.WriteString(")")
	}
	q.WriteString(")")
	if filter.Archived != nil {
		q.WriteString(" AND archived=?")
		args = append(args, *filter.Archived)
	}
	if filter.Kind != nil {
		q.WriteString(" AND kind=?")
		args = append(args, *filter.Kind)
	}
	if filter.Status != nil {
		q.WriteString(" AND status=?")
		args = append(args, *filter.Status)
	}
	if filter.Source != nil {
		if *filter.Source == "none" {
			q.WriteString(" AND source IS NULL")
		} else {
			q.WriteString(" AND source=?")
			args = append(args, *filter.Source)
		}
	}
	if filter.Before != nil {
		q.WriteString(" AND created_at<?")
		args = append(args, *filter.Before)
	}
	if filter.Foreground != nil {
		if *filter.Foreground {
			q.WriteString(" AND (kind<>'agent' OR ")
			foregroundAgent(&q, &args)
			if len(filter.WithSources) > 0 {
				q.WriteString(" OR source IN (")
				for i, source := range filter.WithSources {
					if i > 0 {
						q.WriteString(",")
					}
					q.WriteString("?")
					args = append(args, source)
				}
				q.WriteString(")")
			}
			q.WriteString(")")
		} else {
			q.WriteString(" AND kind='agent' AND NOT ")
			foregroundAgent(&q, &args)
		}
	}
	if filter.IDs != nil {
		q.WriteString(" AND id IN (")
		for i, id := range *filter.IDs {
			if i > 0 {
				q.WriteString(",")
			}
			q.WriteString("?")
			args = append(args, id)
		}
		q.WriteString(")")
	}
	if filter.Limit != nil {
		q.WriteString(" ORDER BY created_at DESC,id DESC LIMIT ?) ORDER BY created_at,id")
		args = append(args, int64(*filter.Limit))
	} else {
		q.WriteString(" ORDER BY created_at,id")
	}
	return q.String(), args
}
func (r *Repo) ListFiltered(ctx context.Context, scopes []Scope, filter ListFilter) ([]Session, error) {
	if len(scopes) == 0 || (filter.Limit != nil && *filter.Limit == 0) || (filter.IDs != nil && len(*filter.IDs) == 0) {
		return []Session{}, nil
	}
	q, args := listQuery("", scopes, filter)
	return r.list(ctx, "sessions", q, args...)
}
func (r *Repo) strings(ctx context.Context, label, query string, args ...any) ([]string, error) {
	rows, err := r.store.Reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, dbError(label, err)
	}
	defer rows.Close()
	result := make([]string, 0)
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, dbError(label, err)
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError(label, err)
	}
	return result, nil
}
func (r *Repo) VisibleIDs(ctx context.Context, workspace string, owner *string) ([]string, error) {
	var q strings.Builder
	args := []any{workspace}
	q.WriteString("SELECT id FROM sessions WHERE workspace_id=?")
	if owner != nil {
		q.WriteString(" AND created_by=?")
		args = append(args, *owner)
	}
	q.WriteString(" AND archived=0 AND (kind<>'agent' OR ")
	foregroundAgent(&q, &args)
	q.WriteString(" OR source='channel')")
	return r.strings(ctx, "session ids", q.String(), args...)
}
func (r *Repo) OpenAgentTitles(ctx context.Context, workspace string) ([]string, error) {
	return r.strings(ctx, "open agent titles", "SELECT lower(title) FROM sessions WHERE workspace_id=? AND archived=0 AND kind='agent'", workspace)
}
func (r *Repo) ListTitleCandidates(ctx context.Context) ([]Session, error) {
	return r.list(ctx, "title candidates", "SELECT "+sessionColumns+" FROM sessions WHERE archived=0 AND status<>'exited' AND kind='agent' AND provider IN ('claude','codex') AND provider_session_id IS NOT NULL AND NOT (COALESCE(json_type(meta_json,'$.title_source'),'')='text' AND json_extract(meta_json,'$.title_source') IN ('user','provider')) ORDER BY created_at DESC")
}

const autoArchiveCandidatesSQL = "SELECT id FROM sessions WHERE archived=0 AND kind='agent' AND id>? AND last_active_at<? ORDER BY id LIMIT ?"

func (r *Repo) AutoArchiveCandidateIDs(ctx context.Context, cutoff chronotime.Time, after string, limit uint32) ([]string, error) {
	if limit < 1 {
		limit = 1
	}
	if limit > 256 {
		limit = 256
	}
	return r.strings(ctx, "auto-archive candidate ids", autoArchiveCandidatesSQL, after, storageTime(cutoff), int64(limit))
}
func (r *Repo) TranscriptPathsForWorkspace(ctx context.Context, workspace string) ([]TranscriptPathRow, error) {
	rows, err := r.store.Reader.QueryContext(ctx, "SELECT id,transcript_path FROM sessions WHERE workspace_id=?", workspace)
	if err != nil {
		return nil, dbError("sessions", err)
	}
	defer rows.Close()
	result := make([]TranscriptPathRow, 0)
	for rows.Next() {
		var row TranscriptPathRow
		var path sql.NullString
		if err := rows.Scan(&row.ID, &path); err != nil {
			return nil, dbError("sessions", err)
		}
		if path.Valid {
			row.Path = &path.String
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError("sessions", err)
	}
	return result, nil
}
func (r *Repo) BrowserSessionCWDs(ctx context.Context, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return []string{}, nil
	}
	raw, _ := json.Marshal(ids)
	return r.strings(ctx, "sessions", "SELECT cwd FROM sessions WHERE id IN (SELECT value FROM json_each(?)) AND json_extract(meta_json,'$.browser')=1", string(raw))
}
func (r *Repo) FindByProviderSession(ctx context.Context, provider string) (*Session, error) {
	s, err := scanSession(r.store.Reader.QueryRowContext(ctx, "SELECT "+sessionColumns+" FROM sessions WHERE provider_session_id=? LIMIT 1", provider))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, dbErrorUnlessCore("session", err)
	}
	return &s, nil
}
func (r *Repo) ProviderSessionIDs(ctx context.Context) ([]string, error) {
	return r.strings(ctx, "sessions", "SELECT provider_session_id FROM sessions WHERE provider_session_id IS NOT NULL")
}
func (r *Repo) ListActiveSince(ctx context.Context, workspace, since string) ([]Session, error) {
	return r.list(ctx, "sessions", "SELECT "+sessionColumns+" FROM sessions WHERE workspace_id=? AND archived=0 AND last_active_at>=? ORDER BY last_active_at DESC", workspace, since)
}
func (r *Repo) ListIdleChannelSessions(ctx context.Context, maxIdle time.Duration) ([]Session, error) {
	if maxIdle < 0 {
		maxIdle = 0
	}
	cutoff, e := chronotime.Now().CheckedAdd(chronotime.DeltaFromDuration(-maxIdle))
	if e != nil {
		return nil, dbError("idle channel cutoff", e)
	}
	return r.list(ctx, "idle channel sessions", "SELECT "+sessionColumns+" FROM sessions WHERE archived=0 AND kind='agent' AND status!='working' AND last_active_at<? AND source='channel' ORDER BY last_active_at", storageTime(cutoff))
}
func (r *Repo) ListArchivedChannelSessionsOlderThan(ctx context.Context, maxAge time.Duration) ([]Session, error) {
	if maxAge < 0 {
		maxAge = 0
	}
	cutoff, e := chronotime.Now().CheckedAdd(chronotime.DeltaFromDuration(-maxAge))
	if e != nil {
		return nil, dbError("archived channel cutoff", e)
	}
	return r.list(ctx, "old archived channel sessions", "SELECT "+sessionColumns+" FROM sessions WHERE archived=1 AND kind='agent' AND last_active_at<? AND source='channel' ORDER BY last_active_at", storageTime(cutoff))
}
func (r *Repo) ListPrunableAgentSessions(ctx context.Context) ([]Session, error) {
	return r.list(ctx, "prunable agent sessions", "SELECT "+sessionColumns+" FROM sessions WHERE kind='agent' AND provider_session_id IS NOT NULL AND status IN ('exited','reconnectable')")
}
func (r *Repo) ListUsageLabels(ctx context.Context) ([]UsageLabelRow, error) {
	rows, err := r.store.Reader.QueryContext(ctx, "SELECT id,workspace_id,title,created_by,kind,CASE WHEN json_valid(meta_json) THEN CASE WHEN json_type(meta_json,'$.source')='text' THEN json_extract(meta_json,'$.source') END END AS source FROM sessions")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]UsageLabelRow, 0)
	for rows.Next() {
		var row UsageLabelRow
		var source sql.NullString
		if err := rows.Scan(&row.ID, &row.WorkspaceID, &row.Title, &row.CreatedBy, &row.Kind, &source); err != nil {
			return nil, err
		}
		if source.Valid {
			row.Source = &source.String
		}
		result = append(result, row)
	}
	return result, rows.Err()
}
func (r *Repo) ListUsageAttribution(ctx context.Context) ([]UsageAttrRow, error) {
	rows, err := r.store.Reader.QueryContext(ctx, "SELECT id,workspace_id,provider,cwd,provider_session_id FROM sessions")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]UsageAttrRow, 0)
	for rows.Next() {
		var row UsageAttrRow
		var provider sql.NullString
		if err := rows.Scan(&row.ID, &row.WorkspaceID, &row.Provider, &row.CWD, &provider); err != nil {
			return nil, err
		}
		if provider.Valid {
			row.ProviderSessionID = &provider.String
		}
		result = append(result, row)
	}
	return result, rows.Err()
}
func (r *Repo) CountByProvider(ctx context.Context, workspace, provider string) (int64, error) {
	var count int64
	err := r.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions WHERE workspace_id=? AND provider=?", workspace, provider).Scan(&count)
	if err != nil {
		return 0, dbError("count sessions", err)
	}
	return count, nil
}
func (r *Repo) ListLiveByMeta(ctx context.Context, workspace string, kind *string, key, value string) ([]Session, error) {
	// The source key is a compile-time identifier. Bind the JSON path instead
	// of interpolating an unconstrained Go string into SQL.
	return r.list(ctx, "sessions by meta", "SELECT "+sessionColumns+" FROM sessions WHERE workspace_id=? AND archived=0 AND status!='exited' AND (? IS NULL OR kind=?) AND json_extract(meta_json,?)=? ORDER BY created_at", workspace, kind, kind, "$."+key, value)
}
func (r *Repo) UnarchivedCWDsUnder(ctx context.Context, prefix string) (map[string]struct{}, error) {
	directory := strings.TrimRight(prefix, "/") + "/"
	rows, err := r.strings(ctx, "sessions cwds under", "SELECT DISTINCT cwd FROM sessions WHERE archived=0 AND substr(cwd,1,length(?1))=?1", directory)
	if err != nil {
		return nil, err
	}
	result := make(map[string]struct{}, len(rows))
	for _, cwd := range rows {
		result[cwd] = struct{}{}
	}
	return result, nil
}
