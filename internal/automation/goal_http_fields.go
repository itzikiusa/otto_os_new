package automation

import (
	"otto/internal/httpjson"
	"strings"
)

type GoalLoopDraft struct {
	Definition      GoalLoopDefinition `json:"definition"`
	SuggestedLimits GoalLoopLimits     `json:"suggested_limits"`
	SuggestedConfig GoalLoopConfig     `json:"suggested_config"`
}

func goalCreateSchema() httpjson.Schema {
	return httpjson.Schema{Name: "CreateGoalLoopReq", Fields: []httpjson.Field{
		{Name: "name", Kind: httpjson.String, Required: true}, {Name: "repo_path", Kind: httpjson.String, Required: true},
		{Name: "definition", Kind: httpjson.Struct, Schema: schemaPointer(goalLoopDefinitionSchema()), Required: true},
		{Name: "limits", Kind: httpjson.Struct, Schema: schemaPointer(goalLoopLimitsSchema()), Required: true},
		{Name: "config", Kind: httpjson.Struct, Schema: schemaPointer(goalLoopConfigSchema()), Required: true},
		{Name: "autostart", Kind: httpjson.Bool, Default: true}}}
}
func goalPatchSchema() httpjson.Schema {
	return httpjson.Schema{Name: "UpdateGoalLoopReq", Fields: []httpjson.Field{
		{Name: "name", Kind: httpjson.String, Nullable: true, Default: true},
		{Name: "limits", Kind: httpjson.Struct, Schema: schemaPointer(goalLoopLimitsSchema()), Nullable: true, Default: true},
		{Name: "config", Kind: httpjson.Struct, Schema: schemaPointer(goalLoopConfigSchema()), Nullable: true, Default: true}}}
}
func goalDefineSchema() httpjson.Schema {
	return httpjson.Schema{Name: "DefineGoalReq", Fields: []httpjson.Field{
		{Name: "provider", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "model", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "mode", Kind: httpjson.String, Nullable: true, Default: true},
		{Name: "seed", Kind: httpjson.String, Required: true}, {Name: "repo_path", Kind: httpjson.String, Required: true},
		{Name: "context", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "feedback", Kind: httpjson.String, Nullable: true, Default: true}}}
}
func validateGoalSettings(config GoalLoopConfig, limits GoalLoopLimits) error {
	switch {
	case len(config.Executors) == 0:
		return invalidTask("a goal loop needs at least one executor")
	case config.Mode != "build" && config.Mode != "research":
		return invalidTask("mode must be build or research")
	case limits.MaxCostUSD != nil:
		return invalidTask("per-loop cost accounting is unavailable; use iteration and runtime limits")
	case limits.MaxIterations == 0 || limits.MaxRuntimeSecs == 0 || limits.PerPhaseTimeoutSecs == 0:
		return invalidTask("iteration, runtime and phase limits must be positive")
	case limits.PerPhaseTimeoutSecs > 86400:
		return invalidTask("per_phase_timeout_secs must be at most 86400 (24 h)")
	}
	return nil
}
func validateGoalDefinition(d *GoalLoopDefinition, config GoalLoopConfig) error {
	if config.Mode == "research" {
		kept := []AcceptanceCriterion{}
		for _, c := range d.AcceptanceCriteria {
			if c.ID != "otto-research-report" {
				kept = append(kept, c)
			}
		}
		command := "test -s findings.md"
		d.AcceptanceCriteria = append(kept, AcceptanceCriterion{ID: "otto-research-report", Text: "Research findings are saved with cited sources", Verify: "A nonempty findings.md report exists; the evaluator checks its citations", VerifyKind: "command", VerifyCmd: &command})
	}
	ids := map[string]bool{}
	for _, c := range d.AcceptanceCriteria {
		if strings.TrimSpace(c.ID) == "" || ids[c.ID] || strings.TrimSpace(c.Text) == "" {
			return invalidTask("criteria need unique nonempty ids and descriptions")
		}
		ids[c.ID] = true
		if c.VerifyKind != "command" && c.VerifyKind != "agent" && c.VerifyKind != "manual" && c.VerifyKind != "human" {
			return invalidTask("verify_kind must be command, agent or human")
		}
	}
	if len(d.AcceptanceCriteria) == 0 {
		return invalidTask("a goal needs at least one acceptance criterion")
	}
	for _, c := range d.AcceptanceCriteria {
		if strings.TrimSpace(c.Verify) == "" {
			return invalidTask("acceptance criterion '" + c.ID + "' needs a non-empty verify")
		}
		if c.VerifyKind == "command" && (c.VerifyCmd == nil || strings.TrimSpace(*c.VerifyCmd) == "") {
			return invalidTask("criterion '" + c.ID + "' is verify_kind=command but has no verify_cmd")
		}
	}
	return nil
}
