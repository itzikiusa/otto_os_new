package sessionsrepo

import (
	"context"
	"database/sql"
	"errors"
	"math"

	"otto/internal/core"
)

// NativeState is transport/control data of one existing Session. The durable
// epoch is reserved transactionally; manager recreation cannot reuse a token.
type NativeState struct {
	Epoch                         uint64
	Phase, ThreadID, ActiveTurnID string
	Revision                      uint64
	DeliveryUnknown               bool
	AccountID, ProviderHome       string
}

func nativeConflict(detail string) error { return core.Error{Kind: core.Conflict, Detail: detail} }

type nativeScanner interface{ Scan(...any) error }

func scanNative(s nativeScanner) (NativeState, error) {
	var n NativeState
	e := s.Scan(&n.Epoch, &n.Phase, &n.ThreadID, &n.ActiveTurnID, &n.Revision, &n.DeliveryUnknown, &n.AccountID, &n.ProviderHome)
	return n, e
}

const nativeColumns = "epoch,phase,thread_id,active_turn_id,revision,delivery_unknown,account_id,provider_home"

func (r *Repo) NativeState(ctx context.Context, id string) (NativeState, error) {
	n, e := scanNative(r.store.Reader.QueryRowContext(ctx, "SELECT "+nativeColumns+" FROM session_agent_state WHERE session_id=?", id))
	if e != nil {
		return n, dbError("native session state", e)
	}
	return n, nil
}
func nativeStateTx(ctx context.Context, tx *sql.Tx, id string, epoch uint64) (NativeState, error) {
	n, e := scanNative(tx.QueryRowContext(ctx, "SELECT "+nativeColumns+" FROM session_agent_state WHERE session_id=?", id))
	if e != nil {
		return n, e
	}
	if n.Epoch != epoch {
		return n, nativeConflict("native session generation changed")
	}
	return n, nil
}
func (r *Repo) ReserveNativeGeneration(ctx context.Context, id, account, home string) (uint64, error) {
	var epoch uint64
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var exists bool
		if e := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE id=?)", id).Scan(&exists); e != nil {
			return e
		}
		if !exists {
			return sql.ErrNoRows
		}
		if _, e := tx.ExecContext(ctx, "INSERT INTO session_agent_state(session_id,account_id,provider_home) VALUES(?,?,?) ON CONFLICT(session_id) DO NOTHING", id, account, home); e != nil {
			return e
		}
		var current NativeState
		var e error
		current, e = scanNative(tx.QueryRowContext(ctx, "SELECT "+nativeColumns+" FROM session_agent_state WHERE session_id=?", id))
		if e != nil {
			return e
		}
		if current.Epoch >= math.MaxInt64 {
			return nativeConflict("native session generation exhausted")
		}
		if current.Epoch > 0 && (current.AccountID != account || current.ProviderHome != home) {
			return nativeConflict("native thread account/home changed; create a new session")
		}
		epoch = current.Epoch + 1
		_, e = tx.ExecContext(ctx, "UPDATE session_agent_state SET epoch=?,phase='bootstrap',active_turn_id='',revision=revision+1 WHERE session_id=?", epoch, id)
		return e
	})
	if e != nil {
		return 0, dbOrNative("reserve native session generation", e)
	}
	return epoch, nil
}
func dbOrNative(label string, e error) error {
	if e == nil {
		return nil
	}
	var domain core.Error
	if errors.As(e, &domain) {
		return e
	}
	return dbError(label, e)
}

// BindNativeThread changes provider attribution and usable control state in one
// transaction. No input admission observes only half of an acknowledged bind.
func (r *Repo) BindNativeThread(ctx context.Context, id string, epoch uint64, thread string) error {
	if thread == "" || len(thread) > 256 {
		return nativeConflict("native thread response has no valid identity")
	}
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		n, e := nativeStateTx(ctx, tx, id, epoch)
		if e != nil {
			return e
		}
		var old sql.NullString
		if e = tx.QueryRowContext(ctx, "SELECT provider_session_id FROM sessions WHERE id=?", id).Scan(&old); e != nil {
			return e
		}
		if old.Valid && old.String != "" && old.String != thread {
			return nativeConflict("native resume returned another thread")
		}
		if n.ThreadID != "" && n.ThreadID != thread {
			return nativeConflict("native thread attribution changed")
		}
		if _, e = tx.ExecContext(ctx, "UPDATE sessions SET provider_session_id=?,status='idle' WHERE id=?", thread, id); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, "UPDATE session_agent_state SET thread_id=?,phase='idle',active_turn_id='',delivery_unknown=0,revision=revision+1 WHERE session_id=? AND epoch=?", thread, id, epoch)
		return e
	})
	if e == nil {
		attributionGeneration.Add(1)
	}
	return dbOrNative("bind native thread", e)
}
func (r *Repo) BeginNativeDispatch(ctx context.Context, id string, epoch uint64, thread string) error {
	return dbOrNative("admit native turn", r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		n, e := nativeStateTx(ctx, tx, id, epoch)
		if e != nil {
			return e
		}
		if n.Phase != "idle" || n.ThreadID != thread || n.DeliveryUnknown {
			return nativeConflict("native thread is busy or requires reconciliation")
		}
		_, e = tx.ExecContext(ctx, "UPDATE session_agent_state SET phase='dispatching',revision=revision+1 WHERE session_id=?", id)
		return e
	}))
}
func (r *Repo) BeginNativeAttach(ctx context.Context, id string, epoch uint64) error {
	return dbOrNative("admit native attachment", r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		n, e := nativeStateTx(ctx, tx, id, epoch)
		if e != nil {
			return e
		}
		if n.Phase != "bootstrap" || n.DeliveryUnknown && n.ThreadID == "" {
			return nativeConflict("native attachment requires reconciliation")
		}
		_, e = tx.ExecContext(ctx, "UPDATE session_agent_state SET phase='attaching',revision=revision+1 WHERE session_id=?", id)
		return e
	}))
}
func (r *Repo) RejectNativeAttach(ctx context.Context, id string, epoch uint64) error {
	return dbOrNative("reject native attachment", r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := nativeStateTx(ctx, tx, id, epoch)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, "UPDATE session_agent_state SET phase='bootstrap',revision=revision+1 WHERE session_id=? AND phase='attaching'", id)
		return e
	}))
}
func (r *Repo) RejectNativeDispatch(ctx context.Context, id string, epoch uint64) error {
	return dbOrNative("reject native turn", r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		n, e := nativeStateTx(ctx, tx, id, epoch)
		if e != nil {
			return e
		}
		if n.Phase != "dispatching" {
			return nil
		}
		_, e = tx.ExecContext(ctx, "UPDATE session_agent_state SET phase='idle',revision=revision+1 WHERE session_id=?", id)
		return e
	}))
}
func (r *Repo) BeginNativeInterrupt(ctx context.Context, id string, epoch uint64, turn string) error {
	return dbOrNative("admit native interrupt", r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		n, e := nativeStateTx(ctx, tx, id, epoch)
		if e != nil {
			return e
		}
		if n.Phase != "working" || n.ActiveTurnID != turn || turn == "" {
			return nativeConflict("native active turn changed or interrupt already requested")
		}
		_, e = tx.ExecContext(ctx, "UPDATE session_agent_state SET phase='interrupting',revision=revision+1 WHERE session_id=?", id)
		return e
	}))
}
func (r *Repo) RejectNativeInterrupt(ctx context.Context, id string, epoch uint64) error {
	return dbOrNative("reject native interrupt", r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := nativeStateTx(ctx, tx, id, epoch)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, "UPDATE session_agent_state SET phase='working',revision=revision+1 WHERE session_id=? AND phase='interrupting'", id)
		return e
	}))
}
func (r *Repo) DisconnectNative(ctx context.Context, id string, epoch uint64, unknown bool) error {
	return dbOrNative("disconnect native session", r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := nativeStateTx(ctx, tx, id, epoch)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, "UPDATE session_agent_state SET phase='disconnected',active_turn_id='',delivery_unknown=MAX(delivery_unknown,?),revision=revision+1 WHERE session_id=?", unknown, id)
		return e
	}))
}

func nativeTerminal(status string) bool {
	return status == "completed" || status == "interrupted" || status == "failed"
}
func (r *Repo) RestoreNativeTurn(ctx context.Context, id string, epoch uint64, thread, turn, status string) error {
	if turn == "" || len(turn) > 256 || (!nativeTerminal(status) && status != "inProgress") {
		return nativeConflict("invalid resumed native turn")
	}
	return dbOrNative("restore native turn", r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		n, e := nativeStateTx(ctx, tx, id, epoch)
		if e != nil {
			return e
		}
		if n.ThreadID != thread {
			return nativeConflict("resumed turn belongs to another thread")
		}
		if n.ActiveTurnID != "" && n.ActiveTurnID != turn {
			return nativeConflict("resumed thread has multiple active turns")
		}
		var old string
		e = tx.QueryRowContext(ctx, "SELECT status FROM session_native_turns WHERE session_id=? AND thread_id=? AND turn_id=?", id, thread, turn).Scan(&old)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if nativeTerminal(old) && !nativeTerminal(status) {
			return nativeConflict("resumed native turn regressed from completed to active")
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO session_native_turns(session_id,thread_id,turn_id,status) VALUES(?,?,?,?) ON CONFLICT(session_id,thread_id,turn_id) DO UPDATE SET status=excluded.status", id, thread, turn, status); e != nil {
			return e
		}
		phase, active, sessionStatus := "idle", "", "idle"
		if status == "inProgress" {
			phase, active, sessionStatus = "working", turn, "working"
		}
		if _, e = tx.ExecContext(ctx, "UPDATE session_agent_state SET phase=?,active_turn_id=?,revision=revision+1 WHERE session_id=?", phase, active, id); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, "UPDATE sessions SET status=? WHERE id=?", sessionStatus, id)
		return e
	}))
}

// ApplyNativeTurn never lets an older inProgress acknowledgement reopen a turn
// already completed by an earlier notification on the same ordered stream.
// ApplyNativeTurn preserves the trusted repository lifecycle API. Historical
// imports/reconciliation never call the observed-evidence notice entry point.
func (r *Repo) ApplyNativeTurn(ctx context.Context, id string, epoch uint64, thread, turn, status string) error {
	_, e := r.applyNativeTurn(ctx, id, epoch, thread, turn, status, false)
	return e
}

// ApplyObservedNativeTurn accepts actual native wire/ACK evidence. Its first
// terminal transition and immutable notice tuple commit atomically.
func (r *Repo) ApplyObservedNativeTurn(ctx context.Context, id string, epoch uint64, thread, turn, status string, noticeEligible bool) (*NativeNotice, error) {
	return r.applyNativeTurn(ctx, id, epoch, thread, turn, status, noticeEligible)
}
func (r *Repo) applyNativeTurn(ctx context.Context, id string, epoch uint64, thread, turn, status string, noticeEligible bool) (*NativeNotice, error) {
	if turn == "" || len(turn) > 256 || (!nativeTerminal(status) && status != "inProgress") {
		return nil, nativeConflict("invalid native turn lifecycle")
	}
	var notice *NativeNotice
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		n, e := nativeStateTx(ctx, tx, id, epoch)
		if e != nil {
			return e
		}
		if n.ThreadID != thread {
			return nativeConflict("native notification belongs to another thread")
		}
		var previous string
		e = tx.QueryRowContext(ctx, "SELECT status FROM session_native_turns WHERE session_id=? AND thread_id=? AND turn_id=?", id, thread, turn).Scan(&previous)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if nativeTerminal(previous) {
			if status == "inProgress" && n.Phase == "dispatching" {
				return nativeConflict("native start reused a completed turn identity")
			}
			if noticeEligible && nativeTerminal(status) {
				notice, e = pendingNativeTerminalNoticeTx(ctx, tx, id, thread, turn, epoch)
				return e
			}
			return nil
		}
		if n.ActiveTurnID != "" && n.ActiveTurnID != turn {
			return nativeConflict("native notification belongs to another active turn")
		}
		if previous == "" && nativeTerminal(status) && n.Phase != "dispatching" && n.ActiveTurnID != turn {
			return nativeConflict("unsolicited native turn completion")
		}
		if status == "inProgress" && n.Phase != "dispatching" && n.Phase != "working" && n.Phase != "interrupting" {
			return nativeConflict("unsolicited native turn start")
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO session_native_turns(session_id,thread_id,turn_id,status) VALUES(?,?,?,?) ON CONFLICT(session_id,thread_id,turn_id) DO UPDATE SET status=excluded.status", id, thread, turn, status); e != nil {
			return e
		}
		phase, active, sessionStatus := "working", turn, "working"
		if nativeTerminal(status) {
			phase, active, sessionStatus = "idle", "", "idle"
		}
		if status == "inProgress" && n.Phase == "interrupting" {
			phase = "interrupting"
		}
		if _, e = tx.ExecContext(ctx, "UPDATE session_agent_state SET phase=?,active_turn_id=?,revision=revision+1 WHERE session_id=?", phase, active, id); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "UPDATE sessions SET status=? WHERE id=?", sessionStatus, id); e != nil {
			return e
		}
		if nativeTerminal(status) && noticeEligible {
			var revision uint64
			if e = tx.QueryRowContext(ctx, "SELECT revision FROM session_agent_state WHERE session_id=?", id).Scan(&revision); e != nil {
				return e
			}
			notice, e = claimNativeNoticeTx(ctx, tx, id, thread, turn, "turn_end", "", epoch, revision)
			return e
		}
		return nil
	})
	if e != nil {
		return nil, dbOrNative("project observed native turn", e)
	}
	return notice, nil
}
