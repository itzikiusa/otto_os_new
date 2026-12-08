package workgraph

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
)

func (r *Repo) AppendEvent(ctx context.Context, ev NewWorkEvent) (WorkEvent, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	_, e := r.write(ctx, "append work event", "INSERT INTO work_events(id,work_item_id,workspace_id,ts,actor,event_type,payload_json,created_at) VALUES(?,?,?,?,?,?,?,?)", id, ev.WorkItemID, ev.WorkspaceID, now, ev.Actor, ev.EventType, payloadText(ev.Payload), now)
	if e != nil {
		return WorkEvent{}, e
	}
	_, e = r.write(ctx, "touch work item", "UPDATE work_items SET last_event_at=?,updated_at=? WHERE id=?", now, now, ev.WorkItemID)
	if e != nil {
		return WorkEvent{}, e
	}
	v, e := scanEvent(r.reader.QueryRowContext(ctx, "SELECT "+eventColumns+" FROM work_events WHERE id=?", id))
	return v, dbError("get work event", e)
}
func (r *Repo) EventsFor(ctx context.Context, id string, limit int64) ([]WorkEvent, error) {
	return readList(ctx, r, "list work events", "SELECT "+eventColumns+" FROM work_events WHERE work_item_id=? ORDER BY ts DESC LIMIT ?", scanEvent, id, max(1, min(1000, limit)))
}
