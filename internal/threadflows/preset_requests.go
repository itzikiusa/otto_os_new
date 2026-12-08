package threadflows

import (
	"encoding/json"
	"fmt"
	"strings"

	"otto/internal/core"
	"otto/internal/serdejson"
)

var presetCategories = []string{"feature", "performance", "review", "testing", "debugging",
	"refactor", "security", "docs", "release", "custom"}

var flowRoleSchema = serdejson.Schema{Name: "FlowRoleAssignment", Fields: []serdejson.Field{
	{Name: "provider", Kind: serdejson.String, Nullable: true},
	{Name: "model", Kind: serdejson.String, Nullable: true},
	{Name: "effort", Kind: serdejson.String, Nullable: true},
}}

var flowRolesSchema = serdejson.Schema{Name: "FlowRoles", Fields: []serdejson.Field{
	{Name: "planner", Kind: serdejson.Struct, Schema: &flowRoleSchema, Default: true},
	{Name: "plan_reviewer", Kind: serdejson.Struct, Schema: &flowRoleSchema, Default: true},
	{Name: "implementer", Kind: serdejson.Struct, Schema: &flowRoleSchema, Default: true},
	{Name: "task_reviewer", Kind: serdejson.Struct, Schema: &flowRoleSchema, Default: true},
	{Name: "lens_reviewer", Kind: serdejson.Struct, Schema: &flowRoleSchema, Default: true},
	{Name: "skeptic", Kind: serdejson.Struct, Schema: &flowRoleSchema, Default: true},
	{Name: "fixer", Kind: serdejson.Struct, Schema: &flowRoleSchema, Default: true},
	{Name: "summarizer", Kind: serdejson.Struct, Schema: &flowRoleSchema, Default: true},
}}

var flowStepSchema = serdejson.Schema{Name: "FlowStepSpec", Fields: []serdejson.Field{
	{Name: "key", Kind: serdejson.String, Required: true},
	{Name: "title", Kind: serdejson.String, Required: true},
	{Name: "kind", Kind: serdejson.Enum, Required: true, Variants: []string{"plan", "plan_review", "scan",
		"task_list", "implement", "task_review", "summary", "full_review", "verify_findings", "fix_loop", "final_summary", "verify_gate"}},
	{Name: "enabled", Kind: serdejson.Bool, Required: true},
	{Name: "skippable", Kind: serdejson.Bool, Required: true},
	{Name: "delegate_to_ai", Kind: serdejson.Bool, Required: true},
	{Name: "multi_model", Kind: serdejson.Bool, Required: true},
	{Name: "budget_secs", Kind: serdejson.Uint64, Required: true},
	{Name: "description", Kind: serdejson.String, Required: true},
}}

var flowConfigSchema = serdejson.Schema{Name: "FlowPresetConfig", Fields: []serdejson.Field{
	{Name: "steps", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &flowStepSchema}, Default: true},
	{Name: "roles", Kind: serdejson.Struct, Schema: &flowRolesSchema, Default: true},
	{Name: "extra_planners", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &flowRoleSchema}, Default: true},
	{Name: "review_lenses", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Default: true},
	{Name: "max_parallel_agents", Kind: serdejson.Usize, Default: true},
	{Name: "max_worktrees", Kind: serdejson.Usize, Default: true},
	{Name: "session_mode", Kind: serdejson.Enum, Variants: []string{"new", "reuse"}, Default: true},
	{Name: "review_fix_iterations", Kind: serdejson.Uint32, Default: true},
	{Name: "delegate_questions_to_ai", Kind: serdejson.Bool, Default: true},
	{Name: "require_build_gate_before_review", Kind: serdejson.Bool, Default: true},
	{Name: "delta_only_rereviews", Kind: serdejson.Bool, Default: true},
	{Name: "shared_context_digest", Kind: serdejson.Bool, Default: true},
	{Name: "enforce_skill_evals", Kind: serdejson.Bool, Default: true},
	{Name: "use_heavy_lock", Kind: serdejson.Bool, Default: true},
	{Name: "default_step_budget_secs", Kind: serdejson.Uint64, Default: true},
	{Name: "max_total_tokens", Kind: serdejson.Uint64, Default: true, Nullable: true},
	{Name: "min_free_disk_gb", Kind: serdejson.Float64, Default: true},
	{Name: "max_ram_percent", Kind: serdejson.Float64, Default: true},
	{Name: "read_only", Kind: serdejson.Bool, Default: true},
	{Name: "capture_before_after", Kind: serdejson.Bool, Default: true},
	{Name: "skills", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Default: true},
	{Name: "instructions", Kind: serdejson.String, Default: true},
}}

var CreatePresetSchema = serdejson.Schema{Name: "CreateFlowPresetReq", Fields: []serdejson.Field{
	{Name: "workspace_id", Kind: serdejson.String, Nullable: true},
	{Name: "name", Kind: serdejson.String, Required: true},
	{Name: "description", Kind: serdejson.String, Default: true},
	{Name: "category", Kind: serdejson.Enum, Nullable: true, Variants: presetCategories},
	{Name: "icon", Kind: serdejson.String, Nullable: true},
	{Name: "shortcut", Kind: serdejson.String, Nullable: true},
	{Name: "config", Kind: serdejson.Struct, Schema: &flowConfigSchema, Required: true},
}}

var UpdatePresetSchema = serdejson.Schema{Name: "UpdateFlowPresetReq", Fields: []serdejson.Field{
	{Name: "workspace_id", Kind: serdejson.String, Nullable: true},
	{Name: "name", Kind: serdejson.String, Nullable: true},
	{Name: "description", Kind: serdejson.String, Nullable: true},
	{Name: "category", Kind: serdejson.Enum, Nullable: true, Variants: presetCategories},
	{Name: "icon", Kind: serdejson.String, Nullable: true},
	{Name: "shortcut", Kind: serdejson.String, Nullable: true},
	{Name: "config", Kind: serdejson.Value, Nullable: true},
}}

// PresetChange retains omitted vs explicitly null shortcuts as separate inputs.
type PresetChange struct {
	WorkspaceID, Name, Description, Category, Icon, Shortcut *string
	HasShortcut                                              bool
	Config                                                   json.RawMessage
}

func DecodePresetChange(fields map[string]json.RawMessage) PresetChange {
	_, hasShortcut := fields["shortcut"]
	return PresetChange{
		WorkspaceID: readString(fields, "workspace_id"), Name: readString(fields, "name"),
		Description: readString(fields, "description"), Category: readString(fields, "category"),
		Icon: readString(fields, "icon"), Shortcut: readString(fields, "shortcut"),
		HasShortcut: hasShortcut, Config: fields["config"],
	}
}

func readString(fields map[string]json.RawMessage, name string) *string {
	var value *string
	if raw := fields[name]; raw != nil {
		_ = json.Unmarshal(raw, &value) // A successful request schema already validated the field.
	}
	return value
}

func decodePresetConfig(raw json.RawMessage) (presetConfig, error) {
	cfg := defaultConfig()
	object, err := typedPresetObject(raw, flowConfigSchema)
	if err != nil {
		return cfg, invalid("invalid flow settings: " + err.Error())
	}
	if err := json.Unmarshal(object, &cfg); err != nil {
		return cfg, invalid("invalid flow settings: " + err.Error())
	}
	return cfg, nil
}

// Use only field names already matched by Serde, including nested fields.
// Go's unmarshal alone would also match case-insensitive unknown field names.
func typedPresetObject(raw json.RawMessage, schema serdejson.Schema) (json.RawMessage, error) {
	fields, problem := serdejson.Parse(raw, schema)
	if problem != nil {
		return nil, problem
	}
	for _, field := range schema.Fields {
		value, present := fields[field.Name]
		if !present {
			continue
		}
		switch {
		case field.Kind == serdejson.Struct:
			object, err := typedPresetObject(value, *field.Schema)
			if err != nil {
				return nil, err
			}
			fields[field.Name] = object
		case field.Kind == serdejson.Array && field.Element != nil && field.Element.Kind == serdejson.Struct:
			var entries []json.RawMessage
			if err := json.Unmarshal(value, &entries); err != nil {
				return nil, err
			}
			for i, entry := range entries {
				object, err := typedPresetObject(entry, *field.Element.Schema)
				if err != nil {
					return nil, err
				}
				entries[i] = object
			}
			raw, err := json.Marshal(entries)
			if err != nil {
				return nil, err
			}
			fields[field.Name] = raw
		}
	}
	return json.Marshal(fields)
}

func invalid(detail string) error { return core.Error{Kind: core.Invalid, Detail: detail} }

func validKey(key string) bool {
	if len(key) == 0 || len(key) > 80 {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func validShortcut(shortcut string) bool {
	if len(shortcut) > 80 {
		return false
	}
	if key, ok := strings.CutPrefix(shortcut, "/"); ok {
		return validKey(key)
	}
	keys := strings.Split(shortcut, "+")
	if len(keys) < 2 {
		return false
	}
	for _, key := range keys {
		if !validKey(key) {
			return false
		}
	}
	return true
}

func validatePreset(row Preset) error {
	if strings.TrimSpace(row.Name) == "" || strings.TrimSpace(row.Icon) == "" {
		return invalid("preset name and icon are required")
	}
	if row.Shortcut != nil && !validShortcut(*row.Shortcut) {
		return invalid("shortcut must be a slash command or key chord")
	}
	cfg := row.Config
	if len(cfg.Steps) < 1 || len(cfg.Steps) > 100 {
		return invalid("a flow needs 1–100 steps with at least one enabled")
	}
	enabled := false
	for _, step := range cfg.Steps {
		enabled = enabled || step.Enabled
	}
	if !enabled {
		return invalid("a flow needs 1–100 steps with at least one enabled")
	}
	const maxBudget = 7 * 86400
	if cfg.MaxParallelAgents < 1 || cfg.MaxParallelAgents > 32 || cfg.MaxWorktrees < 1 ||
		cfg.MaxWorktrees > 32 || cfg.ReviewFixIterations > 20 || len(cfg.ExtraPlanners) > 16 ||
		len(cfg.ReviewLenses) > 32 || cfg.DefaultStepBudgetSecs > maxBudget || cfg.MinFreeDiskGB < 0 ||
		cfg.MaxRAMPercent < 1 || cfg.MaxRAMPercent > 100 || cfg.MaxTotalTokens != nil && *cfg.MaxTotalTokens == 0 {
		return invalid("invalid flow parallelism, budget, review, or resource limit")
	}
	keys := make(map[string]bool, len(cfg.Steps))
	for _, step := range cfg.Steps {
		if !validKey(step.Key) || strings.TrimSpace(step.Title) == "" || keys[step.Key] || step.BudgetSecs > maxBudget {
			return invalid(fmt.Sprintf("invalid or duplicate flow step '%s'", step.Key))
		}
		keys[step.Key] = true
	}
	lenses := make(map[string]bool, len(cfg.ReviewLenses))
	for _, lens := range cfg.ReviewLenses {
		if !validKey(lens) || lenses[lens] {
			return invalid("review lenses must have unique slug names")
		}
		lenses[lens] = true
	}
	if len(lenses) == 0 {
		for _, step := range cfg.Steps {
			if step.Enabled && (step.Kind == "full_review" || step.Kind == "fix_loop") {
				return invalid("review steps require at least one review lens")
			}
		}
	}
	return nil
}
