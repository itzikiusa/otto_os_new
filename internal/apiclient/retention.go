package apiclient

import (
	"context"
	"encoding/json"
)

const HistoryKeepDaysMax int64 = 36500

// RetentionFromSettings preserves the source's opt-in defaults. Fractional,
// negative, overflowing and wrong-type settings do not become deletion limits.
func RetentionFromSettings(settings any) (maxRows, maxDays, keepRuns int64) {
	root, _ := settings.(map[string]any)
	config, _ := root["api_client"].(map[string]any)
	limit := func(key string) int64 {
		v, ok := config[key].(json.Number)
		if !ok {
			return 0
		}
		n, e := v.Int64()
		if e != nil || n < 0 {
			return 0
		}
		return n
	}
	return limit("history_max_rows"), min(limit("history_max_days"), HistoryKeepDaysMax), limit("automation_runs_keep")
}
func (r *Repository) RetentionSettings(ctx context.Context, wid string) (int64, int64, int64) {
	var raw string
	if e := r.store.Reader.QueryRowContext(ctx, "SELECT settings_json FROM workspaces WHERE id=?", wid).Scan(&raw); e != nil {
		return 0, 0, 0
	}
	return RetentionFromSettings(decodeValue(raw))
}
