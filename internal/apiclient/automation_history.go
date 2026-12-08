package apiclient

import (
	"context"
	"database/sql"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"strconv"
)

func (engine *AutomationEngine) recordAutomationHistory(ctx context.Context, run AutomationRun, request Request, row uint64, stepID string, result RunStepResult, secrets []string) {
	snapshot := map[string]any{"source": "automation_run", "automation_run_id": run.ID, "automation_id": run.AutomationID, "request_id": request.ID, "dataset_row": row, "step_result_id": stepID}
	id := core.NewID()
	var status any
	if result.Status != nil {
		status = *result.Status
	}
	err := engine.executor.repo.store.WithWrite(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.WithoutCancel(ctx), "INSERT INTO api_history(id,workspace_id,method,url,status,duration_ms,request_json,response_json,executed_at) VALUES(?,?,?,?,?,?,?,?,?)", id, run.WorkspaceID, request.Method, ScrubString(request.URL, secrets), status, result.DurationMS, jsonText(snapshot), jsonText(result), chronotime.Now().RFC3339())
		return err
	})
	if err == nil {
		_, _ = engine.executor.events.Publish(events.ApiHistoryAppended{WorkspaceID: run.WorkspaceID, EntryID: id, Source: "human", RequestID: &request.ID})
	}
}

func (repo *Repository) retentionSettings(ctx context.Context, wid string) map[string]any {
	var raw string
	if repo.store.Reader.QueryRowContext(ctx, "SELECT settings_json FROM workspaces WHERE id=?", wid).Scan(&raw) != nil {
		return nil
	}
	object, _ := decodeValue(raw).(map[string]any)
	api, _ := object["api_client"].(map[string]any)
	return api
}
func retentionInt(settings map[string]any, key string) int64 {
	if number, ok := settings[key].(json.Number); ok {
		value, err := strconv.ParseInt(string(number), 10, 64)
		if err == nil && value >= 0 {
			return value
		}
	}
	return 0
}
func (engine *AutomationEngine) pruneHistory(ctx context.Context, wid string) {
	engine.executor.repo.pruneConfiguredHistory(ctx, wid)
}
func (engine *AutomationEngine) pruneRuns(ctx context.Context, wid, id string) {
	if keep := retentionInt(engine.executor.repo.retentionSettings(ctx, wid), "automation_runs_keep"); keep > 0 {
		_, _ = engine.executor.repo.PruneRuns(ctx, wid, id, keep)
	}
}

func (repo *Repository) pruneConfiguredHistory(ctx context.Context, wid string) {
	settings := repo.retentionSettings(ctx, wid)
	_, _ = repo.PruneHistory(ctx, wid, retentionInt(settings, "history_max_rows"), min(retentionInt(settings, "history_max_days"), int64(36500)))
}
