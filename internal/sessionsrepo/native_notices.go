package sessionsrepo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
)

// NativeNotice contains no request payload, command, answer, credentials, or
// timestamp. Epoch/revision are the original committed transition's tuple.
type NativeNotice struct {
	SessionID, ID, ThreadID, TurnID, Kind, LogicalKey string
	Epoch, Revision                                   uint64
	State                                             string
}

func nativeNoticeID(session, thread, turn, kind, key string) string {
	encoded, _ := json.Marshal([]string{session, thread, turn, kind, key})
	sum := sha256.Sum256(encoded)
	return "native:" + hex.EncodeToString(sum[:])
}
func scanNativeNotice(row nativeScanner) (NativeNotice, error) {
	var n NativeNotice
	e := row.Scan(&n.SessionID, &n.ID, &n.ThreadID, &n.TurnID, &n.Kind, &n.LogicalKey, &n.Epoch, &n.Revision, &n.State)
	return n, e
}

const nativeNoticeColumns = "session_id,notice_id,thread_id,turn_id,kind,logical_key,epoch,revision,state"

// This primitive must be called inside the transaction accepting actual new
// native evidence. A future request registration calls it in its own same
// transaction; standalone GET/hydration is deliberately not a claim API.
func claimNativeNoticeTx(ctx context.Context, tx *sql.Tx, session, thread, turn, kind, key string, epoch, revision uint64) (*NativeNotice, error) {
	if kind != "turn_end" && kind != "approval" && kind != "question" {
		return nil, nativeConflict("unsupported native notice kind")
	}
	if session == "" || thread == "" || turn == "" || len(key) > 1024 || epoch == 0 {
		return nil, nativeConflict("invalid native notice identity")
	}
	if kind != "turn_end" && key == "" {
		return nil, nativeConflict("native request notice requires stable logical callback identity")
	}
	id := nativeNoticeID(session, thread, turn, kind, key)
	if _, e := tx.ExecContext(ctx, "INSERT INTO session_native_notices(session_id,notice_id,thread_id,turn_id,kind,logical_key,epoch,revision,state) VALUES(?,?,?,?,?,?,?,?,'pending') ON CONFLICT(session_id,notice_id) DO NOTHING", session, id, thread, turn, kind, key, epoch, revision); e != nil {
		return nil, e
	}
	n, e := scanNativeNotice(tx.QueryRowContext(ctx, "SELECT "+nativeNoticeColumns+" FROM session_native_notices WHERE session_id=? AND notice_id=?", session, id))
	if e != nil {
		return nil, e
	}
	if n.State != "pending" {
		return nil, nil
	}
	if n.Epoch != epoch {
		// A transport restart is not new native work. An unpublished older claim
		// cannot be reconstructed as a fresh notice merely by replaying history.
		_, e = tx.ExecContext(ctx, "UPDATE session_native_notices SET state='historical' WHERE session_id=? AND notice_id=? AND state='pending'", session, id)
		return nil, e
	}
	return &n, nil
}

func pendingNativeTerminalNoticeTx(ctx context.Context, tx *sql.Tx, id, thread, turn string, epoch uint64) (*NativeNotice, error) {
	noticeID := nativeNoticeID(id, thread, turn, "turn_end", "")
	n, e := scanNativeNotice(tx.QueryRowContext(ctx, "SELECT "+nativeNoticeColumns+" FROM session_native_notices WHERE session_id=? AND notice_id=?", id, noticeID))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if n.State != "pending" {
		return nil, nil
	}
	if n.Epoch != epoch {
		_, e = tx.ExecContext(ctx, "UPDATE session_native_notices SET state='historical' WHERE session_id=? AND notice_id=? AND state='pending'", id, noticeID)
		return nil, e
	}
	return &n, nil
}

func (r *Repo) FinishNativeNotice(ctx context.Context, n NativeNotice, historical bool) error {
	target := "published"
	if historical {
		target = "historical"
	}
	return dbOrNative("settle native notice", r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		// Identity/order are immutable. Only delivery bookkeeping changes.
		_, e := tx.ExecContext(ctx, "UPDATE session_native_notices SET state=? WHERE session_id=? AND notice_id=? AND epoch=? AND revision=? AND state='pending'", target, n.SessionID, n.ID, n.Epoch, n.Revision)
		return e
	}))
}

// ClaimNativeNoticeDelivery is a durable at-most-once publication claim. The
// bus is not transactional with SQLite; taking this claim before publication
// prevents a later duplicate wire event from resurrecting an attempted notice.
func (r *Repo) ClaimNativeNoticeDelivery(ctx context.Context, n NativeNotice) (bool, error) {
	claimed := false
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		result, e := tx.ExecContext(ctx, "UPDATE session_native_notices SET state='published' WHERE session_id=? AND notice_id=? AND epoch=? AND revision=? AND state='pending'", n.SessionID, n.ID, n.Epoch, n.Revision)
		if e != nil {
			return e
		}
		count, e := result.RowsAffected()
		claimed = count == 1
		return e
	})
	if e != nil {
		return false, dbOrNative("claim native notice delivery", e)
	}
	return claimed, nil
}
