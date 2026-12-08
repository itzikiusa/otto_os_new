package threadflows

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/core"
)

type RunHistoryFilter struct {
	SessionID *string
	Status    *string
	Limit     *uint32
}

func IsRunStatus(status string) bool {
	switch status {
	case "queued", "running", "waiting_input", "paused", "completed", "failed", "cancelled":
		return true
	}
	return false
}

type RunSnapshot struct {
	Run       map[string]json.RawMessage   `json:"run"`
	Steps     []map[string]json.RawMessage `json:"steps"`
	Tasks     []map[string]json.RawMessage `json:"tasks"`
	Questions []map[string]json.RawMessage `json:"questions"`
	Findings  []map[string]json.RawMessage `json:"findings"`
	Agents    []map[string]json.RawMessage `json:"agents"`
}

// Each descriptor is fixed by the predecessor's SQLite row projection.
// User values are separately bound query parameters.
type runReadTable struct {
	table, order, scalars, timestamps, booleans, objects, stringLists string
}

var (
	runTable = runReadTable{
		table: "thread_flow_runs", order: "created_at DESC, id DESC",
		scalars:    "id workspace_id root_session_id preset_id preset_name title prompt cwd status current_step_id current_iteration instructions summary_markdown error_message created_by",
		timestamps: "created_at updated_at finished_at",
		objects:    "config_json context_digest_json metrics_json comparison_json", stringLists: "external_links_json skills_json",
	}
	stepTable = runReadTable{
		table: "thread_flow_steps", order: "step_order, id",
		scalars:    "id run_id step_key title step_order status iteration budget_secs active_secs lock_wait_secs output_summary",
		timestamps: "started_at finished_at", booleans: "delegated_to_ai",
	}
	taskTable = runReadTable{
		table: "thread_flow_tasks", order: "seq, id",
		scalars:    "id run_id seq title description status assigned_provider assigned_model assigned_session_id worktree_path review_notes fix_attempts tokens_used",
		timestamps: "created_at updated_at", objects: "skill_checks_json", stringLists: "owned_files_json required_skills_json",
	}
	questionTable = runReadTable{
		table: "thread_flow_questions", order: "created_at, id",
		scalars:    "id run_id task_id step_key question context status answer answered_by",
		timestamps: "created_at answered_at", booleans: "blocking", stringLists: "options_json",
	}
	findingTable = runReadTable{
		table: "thread_flow_findings", order: "round, created_at, id",
		scalars:    "id run_id round lens severity title file_path line_start symbol claim evidence fingerprint duplicate_of status verifier_note assigned_task_id reviewer_session_id fixer_session_id",
		timestamps: "created_at updated_at",
	}
	agentTable = runReadTable{
		table: "thread_flow_agents", order: "started_at, id",
		scalars:    "id run_id role label provider model session_id task_id lens worktree_path status activity budget_secs active_secs lock_wait_secs tokens_in tokens_out tokens_cached",
		timestamps: "last_heartbeat_at started_at finished_at",
	}
)

func (t runReadTable) selectRows(where string) string {
	var parts []string
	for _, field := range strings.Fields(t.scalars + " " + t.timestamps) {
		parts = append(parts, "'"+field+"',"+field)
	}
	for _, field := range strings.Fields(t.booleans) {
		parts = append(parts, "'"+field+"',json(iif("+field+",'true','false'))")
	}
	for _, field := range strings.Fields(t.objects + " " + t.stringLists) {
		parts = append(parts, "'"+strings.TrimSuffix(field, "_json")+"',json("+field+")")
	}
	return "SELECT json_object(" + strings.Join(parts, ",") + ") FROM " + t.table + " " + where
}

func (t runReadTable) decode(encoded string) (map[string]json.RawMessage, error) {
	var row map[string]json.RawMessage
	if err := json.Unmarshal([]byte(encoded), &row); err != nil {
		return nil, err
	}
	for _, key := range strings.Fields(t.timestamps) {
		var stamp *chronotime.Time
		if err := json.Unmarshal(row[key], &stamp); err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		body, err := json.Marshal(stamp)
		if err != nil {
			return nil, err
		}
		row[key] = body
	}
	for _, field := range strings.Fields(t.stringLists) {
		key := strings.TrimSuffix(field, "_json")
		var values []*string
		if err := json.Unmarshal(row[key], &values); err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		if values == nil {
			return nil, fmt.Errorf("%s must be a string array", key)
		}
		for _, value := range values {
			if value == nil {
				return nil, fmt.Errorf("%s contains a null string", key)
			}
		}
	}
	switch t.table {
	case runTable.table:
		if err := decodeRunFields(row); err != nil {
			return nil, err
		}
	case taskTable.table:
		var checks []struct {
			Skill  *string `json:"skill"`
			Kind   *string `json:"kind"`
			Passed *bool   `json:"passed"`
			Detail *string `json:"detail"`
		}
		if err := json.Unmarshal(row["skill_checks"], &checks); err != nil {
			return nil, err
		}
		if checks == nil {
			return nil, fmt.Errorf("skill_checks must be an array")
		}
		for _, check := range checks {
			if check.Skill == nil {
				return nil, fmt.Errorf("skill check has no skill")
			}
		}
		body, err := json.Marshal(checks)
		if err != nil {
			return nil, err
		}
		row["skill_checks"] = body
	case findingTable.table:
		row["line_start"] = decodeFindingLine(row["line_start"])
	}
	return row, nil
}

type runReadMetrics struct {
	TokensIn             uint64  `json:"tokens_in"`
	TokensOut            uint64  `json:"tokens_out"`
	TokensCached         uint64  `json:"tokens_cached"`
	TokensSavedEstimate  uint64  `json:"tokens_saved_estimate"`
	BudgetUtilizationPct float64 `json:"budget_utilization_pct"`
	ActiveSecs           uint64  `json:"active_secs"`
	LockWaitSecs         uint64  `json:"lock_wait_secs"`
	HeavyLockHolder      *string `json:"heavy_lock_holder"`
	HeavyLockQueueDepth  uint64  `json:"heavy_lock_queue_depth"`
	Resources            *struct {
		FreeDiskGB float64         `json:"free_disk_gb"`
		CPULoadPct float32         `json:"cpu_load_pct"`
		RAMUsedPct float64         `json:"ram_used_pct"`
		Warning    *string         `json:"warning"`
		SampledAt  chronotime.Time `json:"sampled_at"`
	} `json:"resources"`
}

type comparisonReadRow struct {
	Metric   string          `json:"metric"`
	Baseline json.RawMessage `json:"baseline"`
	After    json.RawMessage `json:"after"`
	Delta    json.RawMessage `json:"delta"`
	Improved bool            `json:"improved"`
	Unit     *string         `json:"unit"`
}

func decodeRunFields(row map[string]json.RawMessage) error {
	config, err := decodePresetConfig(row["config"])
	if err != nil {
		return err
	}
	row["config"], err = json.Marshal(config)
	if err != nil {
		return err
	}
	var metrics *runReadMetrics
	if err := json.Unmarshal(row["metrics"], &metrics); err != nil {
		return err
	}
	if metrics == nil {
		return fmt.Errorf("metrics must be an object")
	}
	row["metrics"], err = json.Marshal(metrics)
	if err != nil {
		return err
	}
	var comparison []comparisonReadRow
	if err := json.Unmarshal(row["comparison"], &comparison); err != nil {
		return err
	}
	for i := range comparison {
		item := &comparison[i]
		for _, field := range []*json.RawMessage{&item.Baseline, &item.After, &item.Delta} {
			if *field == nil || bytes.Equal(*field, []byte("null")) {
				*field = json.RawMessage(`""`)
				continue
			}
			if (*field)[0] != '"' {
				var value float64
				if err := json.Unmarshal(*field, &value); err != nil {
					return err
				}
			}
		}
	}
	row["comparison"], err = json.Marshal(comparison)
	return err
}

// The predecessor also accepts line labels and numeric ranges in retained
// findings. SQL INTEGER affinity does not force those older values to integers.
func decodeFindingLine(raw json.RawMessage) json.RawMessage {
	var value string
	if len(raw) != 0 && raw[0] == '"' {
		if err := json.Unmarshal(raw, &value); err != nil {
			return json.RawMessage("null")
		}
		value = strings.TrimLeft(strings.TrimSpace(value), "Ll")
		if i := strings.IndexFunc(value, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
			value = value[:i]
		}
		n, err := strconv.ParseUint(value, 10, 32)
		if err == nil {
			return json.RawMessage(strconv.FormatUint(n, 10))
		}
		return json.RawMessage("null")
	}
	n, err := strconv.ParseFloat(string(raw), 64)
	if err == nil && n >= 0 && math.Trunc(n) <= math.MaxUint32 {
		return json.RawMessage(strconv.FormatUint(uint64(n), 10))
	}
	return json.RawMessage("null")
}

func flowReadError(err error) error {
	if err == nil {
		return nil
	}
	return core.Error{Kind: core.Internal, Detail: "thread flows SQLite: " + err.Error()}
}

func flowRows(ctx context.Context, db presetReader, table runReadTable, where, tail string, args ...any) ([]map[string]json.RawMessage, error) {
	rows, err := db.QueryContext(ctx, table.selectRows(where+" ORDER BY "+table.order+tail), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]json.RawMessage, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		row, err := table.decode(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid %s row: %w", table.table, err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func ListRuns(ctx context.Context, db *sql.DB, workspace string, filter RunHistoryFilter) ([]map[string]json.RawMessage, error) {
	limit := uint32(50)
	if filter.Limit != nil {
		limit = min(*filter.Limit, 500)
	}
	// LIMIT follows ORDER BY and only the declared filter values are bound.
	rows, err := flowRows(ctx, db, runTable,
		`WHERE workspace_id=?1 AND (?2 IS NULL OR root_session_id=?2) AND (?3 IS NULL OR status=?3)`, " LIMIT ?4",
		workspace, filter.SessionID, filter.Status, limit)
	return rows, flowReadError(err)
}

// ReadRunSnapshot authorizes the saved workspace before reading its data.
// Holding no connection during authorization lets the shared role checker use
// the same pool. The snapshot rechecks that workspace in its read transaction.
func ReadRunSnapshot(ctx context.Context, db *sql.DB, id string, authorize func(context.Context, string) error) (RunSnapshot, error) {
	var out RunSnapshot
	var workspace string
	err := db.QueryRowContext(ctx, "SELECT workspace_id FROM thread_flow_runs WHERE id=?", id).Scan(&workspace)
	if errors.Is(err, sql.ErrNoRows) {
		return out, core.Error{Kind: core.NotFound, Detail: "Thread Flow"}
	}
	if err != nil {
		return out, flowReadError(err)
	}
	if err := authorize(ctx, workspace); err != nil {
		return out, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, flowReadError(err)
	}
	defer tx.Rollback()
	var raw string
	err = tx.QueryRowContext(ctx, runTable.selectRows("WHERE id=? AND workspace_id=?"), id, workspace).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return out, core.Error{Kind: core.NotFound, Detail: "Thread Flow " + id}
	}
	if err != nil {
		return out, flowReadError(err)
	}
	out.Run, err = runTable.decode(raw)
	if err != nil {
		return out, flowReadError(err)
	}
	for _, child := range []struct {
		table runReadTable
		rows  *[]map[string]json.RawMessage
	}{{stepTable, &out.Steps}, {taskTable, &out.Tasks}, {questionTable, &out.Questions},
		{findingTable, &out.Findings}, {agentTable, &out.Agents}} {
		*child.rows, err = flowRows(ctx, tx, child.table, "WHERE run_id=?", "", id)
		if err != nil {
			return out, flowReadError(err)
		}
	}
	return out, flowReadError(tx.Commit())
}
