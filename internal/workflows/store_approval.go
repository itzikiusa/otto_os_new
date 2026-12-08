package workflows

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
)

func (s *Store) RecordApproval(ctx context.Context, id, nodeID string, actor *string, note string, expectedVersion *string) (revision int64, e error) {
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		var rev int64
		var status string
		var waiting bool
		var pending, raw *string
		e := tx.QueryRowContext(ctx, `SELECT rev,status,waiting_approval,approval_node_id,(SELECT value FROM json_each(nodes_json) WHERE json_extract(value,'$.node_id')=? LIMIT 1) FROM workflow_runs WHERE id=?`, nodeID, id).Scan(&rev, &status, &waiting, &pending, &raw)
		if e != nil {
			return e
		}
		if status != "running" {
			return conflict("only a running run can be approved or rejected")
		}
		if !waiting {
			return invalid("run is not currently waiting for approval")
		}
		if pending == nil || *pending != nodeID {
			return invalid("approval node_id does not match the pending gate")
		}
		preview := false
		if raw != nil {
			m := bindingFields([]byte(*raw))
			out := bindingFields(m["output"])
			v, ok := out["publication_preview"]
			preview = ok && string(v) != "null"
		}
		if preview || expectedVersion != nil {
			var version *string
			if raw != nil {
				v, e := detailVersion([]byte(*raw))
				if e != nil {
					return e
				}
				version = &v
			}
			if expectedVersion == nil || version == nil || *expectedVersion != *version {
				return conflict("The publication preview changed or was not reviewed. Reload and review it before deciding.")
			}
		}
		e = tx.QueryRowContext(ctx, `UPDATE workflow_runs SET waiting_approval=0,approved_by=?,approval_note=?,approved_at=?,rev=rev+1 WHERE id=? AND rev=? AND status='running' AND waiting_approval=1 AND approval_node_id=? RETURNING rev`, actor, note, chronotime.Now().RFC3339(), id, rev, nodeID).Scan(&revision)
		if errors.Is(e, sql.ErrNoRows) {
			return conflict("The pending approval changed. Reload and review it before deciding.")
		}
		return e
	})
	if ce, ok := e.(interface{ Code() string }); ok {
		_ = ce
		return revision, e
	}
	return revision, dbError("record approval", e)
}
