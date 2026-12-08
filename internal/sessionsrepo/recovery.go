package sessionsrepo

import (
	"context"
	"database/sql"
	"encoding/json"
)

func (r *Repo) MarkDormantExcept(ctx context.Context, keep []string, at string) (DormantPass, error) {
	if keep == nil {
		keep = []string{}
	}
	keepJSON, _ := json.Marshal(keep)
	stamp, _ := json.Marshal(map[string]any{"suspended": map[string]string{"reason": "restart", "at": at}})
	result := DormantPass{Suspended: []SuspendedSession{}, Resumable: []SessionRef{}}
	// Preserve the source's two set-based statements, including separate
	// commits. This is a database recovery query only: no process is adopted.
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "UPDATE sessions SET status='reconnectable',meta_json=json_patch("+metaObject+",?) WHERE archived=0 AND status NOT IN ('reconnectable','exited') AND id NOT IN (SELECT value FROM json_each(?)) RETURNING id,workspace_id,meta_json", string(stamp), string(keepJSON))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var row SuspendedSession
			var meta sql.NullString
			if err := rows.Scan(&row.ID, &row.WorkspaceID, &meta); err != nil {
				return err
			}
			if meta.Valid && json.Valid([]byte(meta.String)) {
				row.Meta = json.RawMessage(meta.String)
			} else {
				row.Meta = json.RawMessage("null")
			}
			result.Suspended = append(result.Suspended, row)
		}
		return rows.Err()
	})
	if err != nil {
		return DormantPass{}, dbError("mark sessions dormant", err)
	}
	err = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "UPDATE sessions SET status='reconnectable' WHERE archived=0 AND status='exited' AND kind='agent' AND provider_session_id IS NOT NULL AND id NOT IN (SELECT value FROM json_each(?)) RETURNING id,workspace_id", string(keepJSON))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var row SessionRef
			if err := rows.Scan(&row.ID, &row.WorkspaceID); err != nil {
				return err
			}
			result.Resumable = append(result.Resumable, row)
		}
		return rows.Err()
	})
	if err != nil {
		return DormantPass{}, dbError("mark exited sessions resumable", err)
	}
	return result, nil
}
