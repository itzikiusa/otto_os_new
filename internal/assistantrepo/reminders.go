package assistantrepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/core"
	"otto/internal/notifications"
	"otto/internal/orderedjson"
)

type ReminderDelivery struct {
	Task   Task
	Turn   *Turn
	Notice notifications.Notice
}

// CompleteReminder matches source's BEGIN IMMEDIATE delivery: recognize legacy
// fragments, validate the actual Notice inside the same transaction and commit
// notice+optional turn+terminal state together. Failure publishes nothing.
func (r *Repo) CompleteReminder(ctx context.Context, id, stamp string) (*ReminderDelivery, error) {
	var delivery *ReminderDelivery
	entered := false
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		entered = true
		task, e := scanTask(tx.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM assistant_tasks WHERE id = ?", id))
		if e != nil {
			return dbError("read reminder delivery", e)
		}
		if task.Kind != "reminder" || (task.State != "queued" && task.State != "running") || task.RunAt == nil || *task.RunAt > stamp {
			return nil
		}
		source := "assistant:reminder:" + task.ID
		var turn *Turn
		if task.ThreadID != nil {
			var existing string
			e = tx.QueryRowContext(ctx, "SELECT id FROM assistant_turns WHERE thread_id = ? AND kind = 'reminder' AND (source_ref = ? OR json_extract(data_json,'$.task_id') = ?) LIMIT 1", task.ThreadID, source, task.ID).Scan(text{value: &existing})
			if !errors.Is(e, sql.ErrNoRows) && e != nil {
				return dbError("find reminder turn", e)
			}
			if errors.Is(e, sql.ErrNoRows) {
				turnID := core.NewID()
				data, _ := orderedjson.Marshal(map[string]string{"task_id": task.ID})
				if _, e = tx.ExecContext(ctx, `INSERT INTO assistant_turns(id,thread_id,role,kind,text,attachments_json,data_json,source_ref,created_at) VALUES(?,?,'system','reminder',?,'[]',?,?,?)`, turnID, task.ThreadID, "⏰ Reminder: "+task.Title, string(data), source, stamp); e != nil {
					return dbError("persist reminder turn", e)
				}
				if _, e = tx.ExecContext(ctx, "UPDATE assistant_threads SET last_turn_at = ?,updated_at = ? WHERE id = ?", stamp, stamp, task.ThreadID); e != nil {
					return dbError("touch reminder thread", e)
				}
				value, e := scanTurn(tx.QueryRowContext(ctx, "SELECT "+turnColumns+" FROM assistant_turns WHERE id = ?", turnID))
				if e != nil {
					return dbError("read reminder turn", e)
				}
				turn = &value
			}
		}
		var noticeID string
		e = tx.QueryRowContext(ctx, "SELECT id FROM notifications WHERE source_key = ? AND user_id IS ?", source, task.OwnerUserID).Scan(text{value: &noticeID})
		if !errors.Is(e, sql.ErrNoRows) && e != nil {
			return dbError("find reminder notification", e)
		}
		if errors.Is(e, sql.ErrNoRows) {
			noticeID = core.NewID()
			if _, e = tx.ExecContext(ctx, `INSERT INTO notifications(id,created_at,read,kind,severity,title,body,source_key,user_id) VALUES(?,?,0,'system','info',?,?,?,?)`, noticeID, stamp, "Reminder: "+task.Title, task.Detail, source, task.OwnerUserID); e != nil {
				return dbError("persist reminder notification", e)
			}
		}
		notice, e := notifications.ScanRow(tx.QueryRowContext(ctx, "SELECT "+notifications.Columns()+" FROM notifications WHERE id = ?", noticeID))
		if e != nil {
			return dbError("read reminder notification", e)
		}
		result, _ := orderedjson.Marshal(map[string]string{"delivered_at": stamp, "origin": task.Origin})
		if _, e = tx.ExecContext(ctx, "UPDATE assistant_tasks SET state = 'done',finished_at = ?,updated_at = ?,needs_you_json = NULL,result_json = ? WHERE id = ?", stamp, stamp, string(result), task.ID); e != nil {
			return dbError("complete reminder delivery", e)
		}
		task, e = scanTask(tx.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM assistant_tasks WHERE id = ?", task.ID))
		if e != nil {
			return dbError("read completed reminder", e)
		}
		delivery = &ReminderDelivery{task, turn, notice}
		return nil
	})
	if err != nil {
		stage := "begin reminder delivery"
		if entered {
			stage = "commit reminder delivery"
		}
		return nil, dbError(stage, err)
	}
	return delivery, nil
}
