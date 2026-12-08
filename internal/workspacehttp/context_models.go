package workspacehttp

import (
	"context"
	"encoding/json"
	"strconv"

	"otto/internal/httpjson"
	"otto/internal/serdejson"
)

type ContextConfig struct {
	Skills          *[]string `json:"skills"`
	Soul            *string   `json:"soul"`
	ExtraContextMD  string    `json:"extra_context_md"`
	GoalMD          string    `json:"goal_md"`
	MemoryMD        string    `json:"memory_md"`
	DecisionsMD     string    `json:"decisions_md"`
	References      []string  `json:"references"`
	Artifacts       []string  `json:"artifacts"`
	ContextVersion  int64     `json:"context_version"`
	IncludeMemory   bool      `json:"include_memory"`
	RepoRulesMD     string    `json:"repo_rules_md"`
	IncludeRepoMap  bool      `json:"include_repo_map"`
	RepoMapMaxLines *uint64   `json:"repo_map_max_lines"`
}

func defaultConfig() ContextConfig {
	return ContextConfig{References: []string{}, Artifacts: []string{}, IncludeMemory: true}
}

type MaterializeProviderResult struct {
	Provider     string   `json:"provider"`
	FilesWritten []string `json:"files_written"`
	Skipped      bool     `json:"skipped"`
}
type PlanSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     uint32 `json:"version"`
}
type PlanFile struct {
	Path        string `json:"path"`
	Kind        string `json:"kind"`
	Enforcement string `json:"enforcement"`
	Size        uint64 `json:"size"`
	FirstLines  string `json:"first_lines"`
	Truncated   bool   `json:"truncated"`
}
type PreviewProvider struct {
	Provider              string      `json:"provider"`
	Skipped               bool        `json:"skipped"`
	Skills                []PlanSkill `json:"skills"`
	Soul                  *string     `json:"soul"`
	Files                 []PlanFile  `json:"files"`
	GeneratedInstructions string      `json:"generated_instructions"`
	InstructionsFileName  *string     `json:"instructions_file_name"`
	GeneratedHooks        *string     `json:"generated_hooks"`
}

// ContextEngine must use the actual library and materialization implementation.
// The HTTP package never substitutes an empty plan for an unavailable engine.
type ContextEngine interface {
	Materialize(context.Context, ContextConfig, string, string) (MaterializeProviderResult, error)
	Preview(context.Context, ContextConfig, string, string) (PreviewProvider, error)
}

func arrayField(name string, nullable bool) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.Array, Default: true, Nullable: nullable, Element: &httpjson.Field{Kind: httpjson.String}}
}
func textField(name string, nullable bool) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.String, Default: true, Nullable: nullable}
}
func boolField(name string, nullable bool) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.Bool, Default: true, Nullable: nullable}
}
func ContextConfigSchema() httpjson.Schema {
	return httpjson.Schema{Name: "WorkspaceContextConfig", Fields: []httpjson.Field{
		arrayField("skills", true), textField("soul", true), textField("extra_context_md", false), textField("goal_md", false), textField("memory_md", false), textField("decisions_md", false), arrayField("references", false), arrayField("artifacts", false), {Name: "context_version", Kind: httpjson.Int64, Default: true}, boolField("include_memory", false), textField("repo_rules_md", false), boolField("include_repo_map", false), {Name: "repo_map_max_lines", Kind: httpjson.Value, Default: true, Nullable: true, Validate: func(raw json.RawMessage) error { _, e := strconv.ParseUint(string(raw), 10, 64); return e }},
	}}
}
func contextUpdateSchema() httpjson.Schema {
	return httpjson.Schema{Name: "UpdateWorkspaceContextReq", Fields: []httpjson.Field{arrayField("skills", true), textField("soul", true), textField("extra_context_md", true), boolField("include_memory", true), boolField("include_repo_map", true), textField("goal_md", true), textField("memory_md", true), textField("decisions_md", true), arrayField("references", true), arrayField("artifacts", true), {Name: "context_version", Kind: httpjson.Int64, Default: true, Nullable: true}}}
}
func previewSchema() httpjson.Schema {
	return httpjson.Schema{Name: "ContextPreviewReq", Fields: []httpjson.Field{textField("provider", true), arrayField("skills", true), textField("soul", true), textField("extra_context_md", true), textField("goal_md", true), textField("memory_md", true), textField("decisions_md", true), arrayField("references", true), arrayField("artifacts", true), boolField("include_memory", true), boolField("include_repo_map", true), textField("cwd", true)}}
}
func ConfigFromSettings(settings any) ContextConfig {
	cfg := defaultConfig()
	raw, e := json.Marshal(settings)
	if e != nil {
		return cfg
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return cfg
	}
	fields, parseErr := serdejson.Parse(obj["context"], ContextConfigSchema())
	if parseErr != nil {
		return cfg
	}
	applyConfig(&cfg, fields)
	return cfg
}
func applyConfig(c *ContextConfig, fields map[string]json.RawMessage) {
	encoded, _ := json.Marshal(fields)
	// Shared schema has already validated every field; decode only the known map.
	_ = json.Unmarshal(encoded, c)
}
