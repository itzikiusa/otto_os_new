package improve

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strings"
)

func DefaultConfig() Config {
	return Config{CadenceMinutes: 60, LookbackHours: 24, SkillAllowlist: []string{}, Autonomy: Tiered, Providers: []string{"claude"}}
}

var configSchema = serdejson.Schema{Name: "SelfImprovementConfig", Fields: []serdejson.Field{
	{Name: "enabled", Kind: serdejson.Bool, Default: true},
	{Name: "cadence_minutes", Kind: serdejson.Uint32, Default: true},
	{Name: "lookback_hours", Kind: serdejson.Uint32, Default: true},
	{Name: "skill_allowlist", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Default: true},
	{Name: "autonomy", Kind: serdejson.Enum, Variants: []string{"tiered", "propose", "auto"}, Default: true},
	{Name: "providers", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Default: true},
	{Name: "live_evolve", Kind: serdejson.Bool, Default: true},
	{Name: "last_run_at", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "next_run_at", Kind: serdejson.String, Nullable: true, Default: true},
}}

// Source effective_config deserializes an already materialized serde Value.
// Preserve duplicate-last Value behavior and numeric kinds before typed decode;
// any malformed config resets the entire block to defaults, not selected fields.
func EffectiveConfig(settings []byte) Config {
	defaults := DefaultConfig()
	value, err := orderedjson.Decode(settings)
	if err != nil {
		return defaults
	}
	root, ok := value.(*orderedjson.Object)
	if !ok {
		return defaults
	}
	block, ok := root.Get("self_improvement")
	if !ok {
		return defaults
	}
	raw, err := orderedjson.Marshal(block)
	if err != nil {
		return defaults
	}
	fields, invalid := serdejson.Parse(raw, configSchema)
	if invalid != nil {
		return defaults
	}
	projectUnitEnums(fields, configSchema)
	canonical, err := json.Marshal(fields)
	if err != nil {
		return defaults
	}
	cfg := defaults
	if json.Unmarshal(canonical, &cfg) != nil {
		return defaults
	}
	return cfg
}
func EffectiveProviders(configured []string) []string {
	out := []string{}
	for _, provider := range configured {
		if provider = strings.TrimSpace(provider); provider != "" {
			out = append(out, provider)
		}
	}
	if len(out) == 0 {
		return []string{"claude"}
	}
	return out
}
