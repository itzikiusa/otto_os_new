package daemon

import (
	"encoding/json"

	"otto/internal/chronotime"
)

// Keep response-only timing on a copy. The same row is read by the executor's
// retained routing and generation checks, which require the original Meta.
func (row savedClosedThread) MarshalJSON() ([]byte, error) {
	type wire savedClosedThread
	projected := wire(row)
	var turn struct {
		Status    string `json:"status"`
		StartedAt string `json:"started_at"`
		EndedAt   string `json:"completed_at"`
	}
	if len(row.latestOwnedTurn) == 0 || json.Unmarshal(row.latestOwnedTurn, &turn) != nil {
		return json.Marshal(projected)
	}
	if _, err := chronotime.ParseRFC3339(turn.StartedAt); err != nil {
		return json.Marshal(projected)
	}
	meta := make(map[string]json.RawMessage)
	if len(row.Meta) != 0 && (json.Unmarshal(row.Meta, &meta) != nil || meta == nil) {
		return json.Marshal(projected)
	}
	clearOutcome := false
	switch turn.Status {
	case "completed", "failed", "interrupted", "cancelled":
		if _, err := chronotime.ParseRFC3339(turn.EndedAt); err == nil {
			meta["last_turn_ended_at"], _ = json.Marshal(turn.EndedAt)
		} else {
			delete(meta, "last_turn_ended_at")
		}
	case "pending", "running":
		delete(meta, "last_turn_ended_at")
		clearOutcome = true
	default:
		return json.Marshal(projected)
	}
	meta["last_turn_started_at"], _ = json.Marshal(turn.StartedAt)
	projected.Meta, _ = json.Marshal(meta)
	if clearOutcome {
		// Omission tells the installed client to keep a cached outcome.
		// Explicit null marks the newest turn as in progress.
		return json.Marshal(struct {
			wire
			LastTurnStatus *string `json:"last_turn_status"`
			LastErrorClass *string `json:"last_error_class"`
		}{wire: projected})
	}
	return json.Marshal(projected)
}
