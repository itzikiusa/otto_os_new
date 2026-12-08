package apiclient

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"time"
)

func (r *Repository) knownSavedHost(ctx context.Context, wid, target string, vars map[string]any) (bool, error) {
	urls, err := r.requestHostURLs(ctx, wid)
	if err != nil {
		return false, err
	}
	for _, raw := range urls {
		if hostOf(Substitute(raw, vars)) == target {
			return true, nil
		}
	}
	rows, err := r.store.Reader.QueryContext(ctx, "SELECT DISTINCT url FROM (SELECT url FROM api_history WHERE workspace_id=? AND source_kind='human' ORDER BY executed_at DESC,id DESC LIMIT 500)", wid)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return false, err
		}
		if hostOf(raw) == target {
			return true, nil
		}
	}
	return false, rows.Err()
}

func historySource(actor Actor) (map[string]any, string, *string) {
	source := map[string]any{"kind": "human", "session_id": nil}
	kind := "human"
	var session *string
	if provenance := actor.Provenance; provenance != nil && provenance.Agent {
		kind, session = "agent", provenance.SessionID
		source = map[string]any{"kind": kind, "session_id": session}
		if session == nil && provenance.Via != nil {
			source["via"] = *provenance.Via
		}
	}
	return source, kind, session
}

func (e *Executor) recordSavedHistory(ctx context.Context, wid, method, url string, actor Actor, requestID string, snapshot map[string]any, response *Response, result any) string {
	source, kind, session := historySource(actor)
	snapshot["source"] = source
	snapshot["request_id"] = requestID
	capHistoryRequest(snapshot)
	var status, duration any
	if response != nil {
		status, duration = int64(response.Status), response.DurationMS
	}
	entry := core.NewID()
	err := e.repo.store.WithWrite(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.WithoutCancel(ctx), "INSERT INTO api_history(id,workspace_id,method,url,status,duration_ms,request_json,response_json,executed_at) VALUES(?,?,?,?,?,?,?,?,?)", entry, wid, method, url, status, duration, jsonText(snapshot), jsonText(result), chronotime.Now().RFC3339())
		return err
	})
	if err != nil {
		return ""
	}
	e.scheduleHistoryPruneAt(wid, time.Now())
	_, _ = e.events.Publish(events.ApiHistoryAppended{WorkspaceID: wid, EntryID: entry, Source: kind, SessionID: session, RequestID: &requestID})
	return entry
}
