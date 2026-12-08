package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"time"

	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
)

const continuationControlKind = "go_continuation"
const continuationEventKind = "go_runtime_event"
const continuationEventLimit = 128

type threadFence struct {
	Generation string `json:"generation"`
	Phase      string `json:"phase"`
}

type continuationRow struct {
	savedClosedThread
	watermark int64
	fence     threadFence
	closed    bool
}

func continuationRowFor(ctx context.Context, tx *sql.Tx, user *identity.User, id string) (continuationRow, error) {
	var thread savedClosedThread
	var reserved int64
	var err error
	if user != nil {
		thread, reserved, _, err = authorizedSavedClosedThread(ctx, tx, *user, id)
	} else {
		// Only an already admitted, host-owned generation settles without a
		// request credential. Its caller must match the exact recorded fence.
		var valid bool
		thread, valid, err = scanSavedClosedThread(tx.QueryRowContext(ctx, `SELECT `+savedThreadColumns+`,`+savedThreadPhase+`,seq_reserved
			FROM agent_runtime_sessions AS runtime WHERE id=? AND `+savedThreadVisible, id), &reserved)
		if err == nil && !valid {
			err = continuationStoreError()
		}
	}
	row := continuationRow{savedClosedThread: thread, watermark: max(thread.LastSequence, reserved)}
	if err != nil {
		return row, err
	}
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT closed,COALESCE((SELECT payload_json FROM agent_runtime_entities
		WHERE session_id = ? AND kind = ? AND entity_id = 'control'), '{}')
		FROM agent_runtime_sessions WHERE id = ?`, id, continuationControlKind, id).Scan(&row.closed, &raw)
	if err != nil || json.Unmarshal(raw, &row.fence) != nil {
		return row, continuationStoreError()
	}
	return row, nil
}

func setThreadFence(ctx context.Context, tx *sql.Tx, id string, fence threadFence) error {
	raw, err := json.Marshal(fence)
	if err != nil {
		return err
	}
	return writeContinuationEntity(ctx, tx, id, continuationControlKind, "control", 0, raw)
}

// Authorize using the current Store writer admission before opening the
// mutation transaction. The credential lookup itself can touch its session.
func (e *savedThreadExecutor) withThreadWriteAuthority(ctx context.Context, reauthorize func(context.Context) error,
	write func(context.Context, *sql.Tx) error) error {
	return e.store.WithWriteScope(ctx, func(ctx context.Context) error {
		if err := reauthorize(ctx); err != nil {
			return err
		}
		return e.store.WithWrite(ctx, func(tx *sql.Tx) error { return write(ctx, tx) })
	})
}

func continuationStoreError() error {
	return core.Error{Kind: core.Internal, Detail: "save structured thread continuation"}
}

func continuationConflict(detail string) error {
	return core.Error{Kind: core.Conflict, Detail: detail}
}

func writeContinuationEntity(ctx context.Context, tx *sql.Tx, id, kind, entity string, sequence int64, raw json.RawMessage) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json)
		VALUES (?,?,?,?,?) ON CONFLICT(session_id,kind,entity_id)
		DO UPDATE SET sequence=excluded.sequence,payload_json=excluded.payload_json`, id, kind, entity, sequence, string(raw))
	return err
}

type continuationEvent struct {
	eventType, kind, entity, key string
	body                         map[string]any
}

func providerSessionEvent(thread SavedThreadResume, phase, stamp string) continuationEvent {
	var model *string
	if thread.Model != "" {
		model = &thread.Model
	}
	return continuationEvent{"provider_session.updated", "provider_session", "session", "provider_session",
		map[string]any{"status": phase, "cwd": thread.CWD, "model": model, "updated_at": stamp, "last_error": nil, "provider": thread.Provider}}
}

func (e *savedThreadExecutor) saveEvents(ctx context.Context, tx *sql.Tx, row *continuationRow, at time.Time, changes ...continuationEvent) ([]events.AgentRuntimeEvent, error) {
	return saveThreadEvents(ctx, tx, row, at, changes...)
}

// Projection, ordered event and sequence watermark are one transaction. Only
// the committed envelope is published outside the write transaction.
func saveThreadEvents(ctx context.Context, tx *sql.Tx, row *continuationRow, at time.Time, changes ...continuationEvent) ([]events.AgentRuntimeEvent, error) {
	if len(changes) == 0 || row.watermark > math.MaxInt64-int64(len(changes)) {
		return nil, continuationStoreError()
	}
	out := make([]events.AgentRuntimeEvent, 0, len(changes))
	for _, change := range changes {
		row.watermark++
		wire := map[string]any{"type": change.eventType, "ts": at.Format(time.RFC3339Nano),
			"session_id": row.ID, "sequence": row.watermark}
		if change.kind != "" {
			raw, err := json.Marshal(change.body)
			if err != nil {
				return nil, err
			}
			if err := writeContinuationEntity(ctx, tx, row.ID, change.kind, change.entity, row.watermark, raw); err != nil {
				return nil, err
			}
			wire[change.key] = change.body
		} else {
			for key, value := range change.body {
				wire[key] = value
			}
		}
		raw, err := json.Marshal(wire)
		if err != nil {
			return nil, err
		}
		if err := writeContinuationEntity(ctx, tx, row.ID, continuationEventKind, strconv.FormatInt(row.watermark, 10), row.watermark, raw); err != nil {
			return nil, err
		}
		out = append(out, events.AgentRuntimeEvent{WorkspaceID: row.WorkspaceID, SessionID: row.ID, OwnerID: row.CreatedBy, Event: raw})
	}
	_, err := tx.ExecContext(ctx, `UPDATE agent_runtime_sessions SET last_seq = ?, seq_reserved = ?, last_active_at = ? WHERE id = ?`,
		row.watermark, row.watermark, at.Format(time.RFC3339Nano), row.ID)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM agent_runtime_entities WHERE session_id = ? AND kind = ? AND sequence <= ?`,
		row.ID, continuationEventKind, row.watermark-continuationEventLimit); err != nil {
		return nil, err
	}
	row.LastSequence = row.watermark
	return out, nil
}

func nextSavedOrdinals(ctx context.Context, tx *sql.Tx, id string) (int64, int64, error) {
	var turn, item int64
	err := tx.QueryRowContext(ctx, `SELECT
		COALESCE(MAX(CASE WHEN kind='turn' AND json_valid(payload_json) THEN CAST(json_extract(payload_json,'$.ordinal') AS INTEGER) END), 0),
		COALESCE(MAX(CASE WHEN kind='turn_item' AND json_valid(payload_json) THEN CAST(json_extract(payload_json,'$.ordinal') AS INTEGER) END), 0)
		FROM agent_runtime_entities WHERE session_id=? AND kind IN ('turn','turn_item')`, id).Scan(&turn, &item)
	if err != nil || turn < 0 || item < 0 || turn >= math.MaxUint32 || item >= math.MaxUint32-1 {
		return 0, 0, continuationStoreError()
	}
	return turn + 1, item + 1, nil
}

func checkSavedQueueEmpty(ctx context.Context, tx *sql.Tx, id string) error {
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT payload_json FROM agent_runtime_entities
		WHERE session_id = ? AND kind = 'queue' AND entity_id = 'queue'`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	var queue []json.RawMessage
	if err != nil || json.Unmarshal(raw, &queue) != nil {
		return continuationStoreError()
	}
	if len(queue) != 0 {
		return continuationConflict("this thread has saved queued messages")
	}
	return nil
}
