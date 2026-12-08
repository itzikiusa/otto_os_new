package improve

import (
	"encoding/json"
	"otto/internal/orderedjson"
)

// WriteConfig replaces the source self_improvement block in an already-valid
// settings Value, retaining other keys and their insertion positions.
func WriteConfig(settings json.RawMessage, cfg Config) (json.RawMessage, error) {
	value, err := orderedjson.Decode(settings)
	if err != nil {
		return nil, err
	}
	value, err = writeConfigValue(value, cfg)
	if err != nil {
		return nil, err
	}
	return orderedjson.Marshal(value)
}
func writeConfigValue(value any, cfg Config) (any, error) {
	root := orderedjson.Clone(value)
	if cfg.SkillAllowlist == nil {
		cfg.SkillAllowlist = []string{}
	}
	if cfg.Providers == nil {
		cfg.Providers = []string{}
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	block, err := orderedjson.Decode(raw)
	if err != nil {
		return nil, err
	}
	switch object := root.(type) {
	case *orderedjson.Object:
		object.Set("self_improvement", block)
	case map[string]any:
		object["self_improvement"] = block
	default:
		freshRoot := orderedjson.New()
		freshRoot.Set("self_improvement", block)
		root = freshRoot
	}
	return root, nil
}
