package sessionsrepo

import (
	"context"
	"database/sql"
)

// RecordNativeQuestion commits only immutable request-notice identity/order.
// Display bodies, raw RPC IDs and answers are deliberately not persistent.
func (r *Repo) RecordNativeQuestion(ctx context.Context, id string, epoch uint64, thread, turn, logical string, attention bool) (uint64, *NativeNotice, error) {
	var revision uint64
	var notice *NativeNotice
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		n, e := nativeStateTx(ctx, tx, id, epoch)
		if e != nil {
			return e
		}
		if n.ThreadID != thread || n.ActiveTurnID != turn || n.Phase != "working" {
			return nativeConflict("native request does not belong to the active turn")
		}
		if _, e = tx.ExecContext(ctx, "UPDATE session_agent_state SET revision=revision+1 WHERE session_id=?", id); e != nil {
			return e
		}
		if e = tx.QueryRowContext(ctx, "SELECT revision FROM session_agent_state WHERE session_id=?", id).Scan(&revision); e != nil {
			return e
		}
		if attention {
			notice, e = claimNativeNoticeTx(ctx, tx, id, thread, turn, "question", logical, epoch, revision)
			if e != nil {
				return e
			}
			if notice != nil {
				revision = notice.Revision
			}
		}
		return nil
	})
	if e != nil {
		return 0, nil, dbOrNative("record native question identity", e)
	}
	return revision, notice, nil
}
func (r *Repo) AdvanceNativeRequestRevision(ctx context.Context, id string, epoch uint64) error {
	return dbOrNative("advance native request state", r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, e := nativeStateTx(ctx, tx, id, epoch); e != nil {
			return e
		}
		_, e := tx.ExecContext(ctx, "UPDATE session_agent_state SET revision=revision+1 WHERE session_id=?", id)
		return e
	}))
}
