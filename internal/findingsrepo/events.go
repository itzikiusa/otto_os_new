package findingsrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"otto/internal/core"
	"otto/internal/findingmodel"
	"otto/internal/orderedjson"
	"otto/internal/state"
)

type Events struct{ store *state.Store }

func NewEvents(store *state.Store) *Events { return &Events{store: store} }
func event(row row) findingmodel.FindingEvent {
	raw := text(row, "detail_json")
	if row["detail_json"] == nil {
		raw = "{}"
	}
	value, err := orderedjson.Decode([]byte(raw))
	var detail json.RawMessage
	if err != nil {
		detail = json.RawMessage("null")
	} else {
		detail, _ = orderedjson.Marshal(value)
	}
	return findingmodel.FindingEvent{ID: text(row, "id"), FindingID: text(row, "finding_id"), Kind: text(row, "kind"), Actor: text(row, "actor"), FromStatus: optional(row, "from_status"), ToStatus: optional(row, "to_status"), Detail: detail, CreatedAt: text(row, "created_at")}
}
func (e *Events) Append(ctx context.Context, findingID, workspaceID, kind, actor string, from, to *string, detail json.RawMessage) (out findingmodel.FindingEvent, err error) {
	raw := "null"
	if detail != nil {
		value, parseErr := orderedjson.Decode(detail)
		if parseErr != nil {
			return out, core.Error{Kind: core.Invalid, Detail: "finding event detail: " + parseErr.Error()}
		}
		encoded, encodeErr := orderedjson.Marshal(value)
		if encodeErr != nil {
			return out, encodeErr
		}
		raw = string(encoded)
	}
	id := core.NewID()
	now := timestamp()
	err = e.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, failure := tx.ExecContext(ctx, `INSERT INTO finding_events (id, finding_id, workspace_id, kind, actor, from_status, to_status, detail_json, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, findingID, workspaceID, kind, actor, from, to, raw, now)
		if failure != nil {
			return dbError("append finding event", failure)
		}
		row, failure := one(ctx, tx, "get finding event", "SELECT * FROM finding_events WHERE id = ?", id)
		if failure == nil {
			out = event(row)
		}
		return failure
	})
	return out, dbError("append finding event", err)
}
func (e *Events) ListForFinding(ctx context.Context, id string) ([]findingmodel.FindingEvent, error) {
	items, err := rows(ctx, e.store.Reader, "list finding events", "SELECT * FROM finding_events WHERE finding_id = ? ORDER BY created_at, id", id)
	out := make([]findingmodel.FindingEvent, 0, len(items))
	for _, row := range items {
		out = append(out, event(row))
	}
	return out, err
}
func (e *Events) ListForFindings(ctx context.Context, ids []string) (map[string][]findingmodel.FindingEvent, error) {
	out := map[string][]findingmodel.FindingEvent{}
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		items, err := rows(ctx, e.store.Reader, "list finding events (batch)", "SELECT * FROM finding_events WHERE finding_id IN ("+marks(len(chunk))+") ORDER BY finding_id, created_at, id", args...)
		if err != nil {
			return nil, err
		}
		for _, row := range items {
			entry := event(row)
			out[entry.FindingID] = append(out[entry.FindingID], entry)
		}
	}
	return out, nil
}
