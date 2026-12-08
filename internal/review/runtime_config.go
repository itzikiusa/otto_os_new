package review

import (
	"context"
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

func (r *Runtime) LoadConfig(ctx context.Context) Config {
	provider := r.DefaultReviewProvider(ctx)
	raw, e := r.o.Settings.Get(ctx, "pr_review")
	if e == nil && len(raw) > 0 {
		raw, e = storedReviewValue(raw)
	}
	if e == nil && len(raw) > 0 {
		var cfg Config
		if json.Unmarshal(raw, &cfg) == nil {
			return cfg
		}
	}
	return DefaultConfig(provider)
}
func (r *Runtime) LoadPresets(ctx context.Context) []ConfigPreset {
	raw, e := r.o.Settings.Get(ctx, "pr_review_presets")
	if e == nil && len(raw) > 0 {
		raw, e = storedReviewValue(raw)
	}
	if e != nil || len(raw) == 0 {
		return []ConfigPreset{}
	}
	schema := serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &serdejson.Schema{Name: "ReviewConfigPreset", Fields: []serdejson.Field{requiredString("id"), requiredString("name"), {Name: "config", Kind: serdejson.Struct, Schema: &configSchema, Required: true}}}}}
	decoded, n, parseErr := serdejson.DecodeFieldPrefix(raw, schema)
	if parseErr != nil || trim(string(raw[n:])) != "" {
		return []ConfigPreset{}
	}
	var presets []ConfigPreset
	if json.Unmarshal(decoded, &presets) != nil {
		return []ConfigPreset{}
	}
	return presets
}
func (r *Runtime) LoadRepoBinding(ctx context.Context, id string) *RepoBinding {
	raw, e := r.o.Settings.Get(ctx, RepoReviewBindingKey(id))
	if e == nil && len(raw) > 0 {
		raw, e = storedReviewValue(raw)
	}
	if e != nil || len(raw) == 0 {
		return nil
	}
	var binding RepoBinding
	schema := serdejson.Schema{Name: "RepoReviewBinding", Fields: []serdejson.Field{optionalString("preset_id"), {Name: "config", Kind: serdejson.Struct, Schema: &configSchema, Nullable: true, Default: true}}}
	if decodeDTO(raw, schema, &binding) != nil {
		return nil
	}
	return &binding
}
func (r *Runtime) LoadConfigForRepo(ctx context.Context, id string) Config {
	if binding := r.LoadRepoBinding(ctx, id); binding != nil {
		if binding.Config != nil {
			return *binding.Config
		}
		if binding.PresetID != nil {
			for _, p := range r.LoadPresets(ctx) {
				if p.ID == *binding.PresetID {
					return p.Config
				}
			}
		}
	}
	return r.LoadConfig(ctx)
}

// SettingsRepo in Rust returns serde_json::Value before typed from_value.
// Materialize once to collapse duplicate object keys (last wins), rather than
// applying the stricter direct typed JSON visitor to the original stored text.
func storedReviewValue(raw []byte) ([]byte, error) {
	value, e := orderedjson.Decode(raw)
	if e != nil {
		return nil, e
	}
	return orderedjson.Marshal(value)
}
