// Package threadflows owns persisted Thread Flow data independently from Workflows.
package threadflows

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/core"
)

//go:embed builtins.json
var builtinDefinitions []byte

type roleAssignment struct {
	Provider *string `json:"provider"`
	Model    *string `json:"model"`
	Effort   *string `json:"effort"`
}

type roleAssignments struct {
	Planner      roleAssignment `json:"planner"`
	PlanReviewer roleAssignment `json:"plan_reviewer"`
	Implementer  roleAssignment `json:"implementer"`
	TaskReviewer roleAssignment `json:"task_reviewer"`
	LensReviewer roleAssignment `json:"lens_reviewer"`
	Skeptic      roleAssignment `json:"skeptic"`
	Fixer        roleAssignment `json:"fixer"`
	Summarizer   roleAssignment `json:"summarizer"`
}

type flowStep struct {
	Key          string `json:"key"`
	Title        string `json:"title"`
	Kind         string `json:"kind"`
	Enabled      bool   `json:"enabled"`
	Skippable    bool   `json:"skippable"`
	DelegateToAI bool   `json:"delegate_to_ai"`
	MultiModel   bool   `json:"multi_model"`
	BudgetSecs   uint64 `json:"budget_secs"`
	Description  string `json:"description"`
}

type presetConfig struct {
	Steps                        []flowStep       `json:"steps"`
	Roles                        roleAssignments  `json:"roles"`
	ExtraPlanners                []roleAssignment `json:"extra_planners"`
	ReviewLenses                 []string         `json:"review_lenses"`
	MaxParallelAgents            uint64           `json:"max_parallel_agents"`
	MaxWorktrees                 uint64           `json:"max_worktrees"`
	SessionMode                  string           `json:"session_mode"`
	ReviewFixIterations          uint32           `json:"review_fix_iterations"`
	DelegateQuestionsToAI        bool             `json:"delegate_questions_to_ai"`
	RequireBuildGateBeforeReview bool             `json:"require_build_gate_before_review"`
	DeltaOnlyRereviews           bool             `json:"delta_only_rereviews"`
	SharedContextDigest          bool             `json:"shared_context_digest"`
	EnforceSkillEvals            bool             `json:"enforce_skill_evals"`
	UseHeavyLock                 bool             `json:"use_heavy_lock"`
	DefaultStepBudgetSecs        uint64           `json:"default_step_budget_secs"`
	MaxTotalTokens               *uint64          `json:"max_total_tokens"`
	MinFreeDiskGB                float64          `json:"min_free_disk_gb"`
	MaxRAMPercent                float64          `json:"max_ram_percent"`
	ReadOnly                     bool             `json:"read_only"`
	CaptureBeforeAfter           bool             `json:"capture_before_after"`
	Skills                       []string         `json:"skills"`
	Instructions                 string           `json:"instructions"`
}

func defaultConfig() presetConfig {
	return presetConfig{
		Steps: []flowStep{}, ExtraPlanners: []roleAssignment{}, Skills: []string{},
		ReviewLenses:      []string{"correctness", "security", "performance", "architecture", "tests", "usability"},
		MaxParallelAgents: 3, MaxWorktrees: 3, SessionMode: "new", ReviewFixIterations: 2,
		RequireBuildGateBeforeReview: true, DeltaOnlyRereviews: true, SharedContextDigest: true,
		EnforceSkillEvals: true, UseHeavyLock: true, MinFreeDiskGB: 20, MaxRAMPercent: 92,
	}
}

type Preset struct {
	ID          string          `json:"id"`
	WorkspaceID *string         `json:"workspace_id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Category    string          `json:"category"`
	Icon        string          `json:"icon"`
	Shortcut    *string         `json:"shortcut"`
	Builtin     bool            `json:"builtin"`
	Config      presetConfig    `json:"config"`
	CreatedAt   chronotime.Time `json:"created_at"`
	UpdatedAt   chronotime.Time `json:"updated_at"`
}

type factoryEntry struct {
	ID, Name, Description, Category, Icon, Shortcut string
	Steps                                           []string
}

func factoryPresets() ([]Preset, error) {
	var defs struct {
		Steps   []flowStep
		Presets []factoryEntry
	}
	if err := json.Unmarshal(builtinDefinitions, &defs); err != nil {
		return nil, err
	}
	steps := make(map[string]flowStep, len(defs.Steps))
	for _, step := range defs.Steps {
		step.Enabled = true
		step.Skippable = step.Kind != "final_summary"
		step.MultiModel = step.Kind == "plan" || step.Key == "perf_scan" || step.Key == "security_scan"
		steps[step.Key] = step
	}
	out := make([]Preset, 0, len(defs.Presets))
	for _, def := range defs.Presets {
		config := defaultConfig()
		config.ReadOnly = def.ID == "pr-review-readonly"
		config.CaptureBeforeAfter = def.ID == "performance-optimization"
		config.ReviewFixIterations = 0
		for _, key := range def.Steps {
			step, ok := steps[key]
			if !ok {
				return nil, fmt.Errorf("unknown factory flow step %q", key)
			}
			config.Steps = append(config.Steps, step)
			if step.Kind == "fix_loop" {
				config.ReviewFixIterations = 2
				if def.ID == "review-fix-loop" {
					config.ReviewFixIterations = 3
				}
			}
		}
		shortcut := def.Shortcut
		out = append(out, Preset{ID: def.ID, Name: def.Name, Description: def.Description,
			Category: def.Category, Icon: def.Icon, Shortcut: &shortcut, Builtin: true, Config: config})
	}
	return out, nil
}

func normalizeFactoryBudget(config *presetConfig) {
	if config.DefaultStepBudgetSecs != 600 {
		return
	}
	for _, step := range config.Steps {
		if step.BudgetSecs != 600 {
			return
		}
	}
	config.DefaultStepBudgetSecs = 0
	for i := range config.Steps {
		config.Steps[i].BudgetSecs = 0
	}
}

type presetRow struct {
	Preset
	creator *string
}

type presetReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const presetColumns = `id,workspace_id,name,description,category,icon,shortcut,
	builtin,config_json,created_by,created_at,updated_at`

type presetRecord struct {
	row                          presetRow
	config, createdAt, updatedAt string
}

func scanPreset(source interface{ Scan(...any) error }) (presetRecord, error) {
	var rec presetRecord
	var builtin int
	row := &rec.row
	err := source.Scan(&row.ID, &row.WorkspaceID, &row.Name, &row.Description, &row.Category,
		&row.Icon, &row.Shortcut, &builtin, &rec.config, &row.creator, &rec.createdAt, &rec.updatedAt)
	if err != nil {
		return rec, err
	}
	row.Builtin = builtin != 0
	row.UpdatedAt, err = chronotime.ParseRFC3339(rec.updatedAt)
	return rec, err
}

func (rec presetRecord) decode() (presetRow, error) {
	row := rec.row
	var err error
	row.CreatedAt, err = chronotime.ParseRFC3339(rec.createdAt)
	if err != nil {
		return row, err
	}
	row.Config = defaultConfig()
	if !strings.HasPrefix(strings.TrimSpace(rec.config), "{") {
		return row, fmt.Errorf("stored preset config is not an object")
	}
	if err := json.Unmarshal([]byte(rec.config), &row.Config); err != nil {
		return row, err
	}
	if row.Config.Steps == nil || row.Config.ExtraPlanners == nil || row.Config.ReviewLenses == nil || row.Config.Skills == nil {
		return row, fmt.Errorf("stored preset config contains null arrays")
	}
	return row, nil
}

// ListPresets projects factory defaults in a single read without changing saved rows.
func ListPresets(ctx context.Context, db *sql.DB, workspace *string) ([]Preset, error) {
	rows, err := listPresets(ctx, db, workspace)
	if err != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "thread flows presets: " + err.Error()}
	}
	out := make([]Preset, len(rows))
	for i := range rows {
		out[i] = rows[i].Preset
	}
	return out, nil
}

func listPresets(ctx context.Context, db presetReader, workspace *string) ([]presetRow, error) {
	factory, err := factoryPresets()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT `+presetColumns+` FROM thread_flow_presets
		WHERE workspace_id IS NULL OR workspace_id = ? ORDER BY workspace_id IS NOT NULL,id`, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	merged := make(map[string]presetRow, len(factory))
	for _, preset := range factory {
		merged[preset.ID] = presetRow{Preset: preset}
	}
	for rows.Next() {
		record, err := scanPreset(rows)
		if err != nil {
			return nil, err
		}
		saved := record.row
		if _, known := merged[saved.ID]; known && saved.creator == nil && saved.WorkspaceID == nil && saved.UpdatedAt.Unix() == 0 {
			continue
		}
		row, err := record.decode()
		if err != nil {
			return nil, err
		}
		if row.Builtin {
			normalizeFactoryBudget(&row.Config)
			if row.WorkspaceID != nil {
				row.ID = strings.TrimSuffix(row.ID, "@"+*row.WorkspaceID)
			}
		}
		merged[row.ID] = row
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]presetRow, 0, len(merged))
	for _, preset := range factory {
		out = append(out, merged[preset.ID])
		delete(merged, preset.ID)
	}
	keys := make([]string, 0, len(merged))
	for id := range merged {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	for _, id := range keys {
		out = append(out, merged[id])
	}
	return out, nil
}
