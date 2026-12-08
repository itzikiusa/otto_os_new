package review

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

func requiredString(n string) serdejson.Field {
	return serdejson.Field{Name: n, Kind: serdejson.String, Required: true}
}
func optionalString(n string) serdejson.Field {
	return serdejson.Field{Name: n, Kind: serdejson.String, Nullable: true, Default: true}
}
func list(n string, e serdejson.Field, def bool) serdejson.Field {
	return serdejson.Field{Name: n, Kind: serdejson.Array, Element: &e, Default: def, Required: !def}
}

var agentConfigSchema = serdejson.Schema{Name: "ReviewAgentCfg", Fields: []serdejson.Field{requiredString("name"), requiredString("provider"), list("providers", serdejson.Field{Kind: serdejson.String}, true), requiredString("model"), requiredString("prompt"), {Name: "skill", Kind: serdejson.String, Default: true}}}
var configSchema = serdejson.Schema{Name: "ReviewConfig", Fields: []serdejson.Field{list("agents", serdejson.Field{Kind: serdejson.Struct, Schema: &agentConfigSchema}, false), {Name: "summarizer", Kind: serdejson.Struct, Schema: &agentConfigSchema, Required: true}, list("custom_presets", serdejson.Field{Kind: serdejson.Struct, Schema: &agentConfigSchema}, true), {Name: "max_attempts", Kind: serdejson.Uint32, Default: true, Nullable: true}, {Name: "timeout_secs", Kind: serdejson.Uint64, Default: true, Nullable: true}, {Name: "mode", Kind: serdejson.Enum, Variants: []string{"fan_out", "orchestrator"}, Default: true, Nullable: true}}}
var findingSchema = serdejson.Schema{Name: "ReviewFinding", Fields: []serdejson.Field{optionalString("path"), {Name: "line", Kind: serdejson.Uint32, Nullable: true, Default: true}, {Name: "line_end", Kind: serdejson.Uint32, Nullable: true, Default: true}, requiredString("severity"), requiredString("body"), optionalString("lens")}}
var agentStateSchema = serdejson.Schema{Name: "ReviewAgentState", Fields: []serdejson.Field{requiredString("name"), requiredString("provider"), requiredString("model"), requiredString("status"), requiredString("note"), {Name: "comment_count", Kind: serdejson.Uint32, Required: true}, optionalString("session_id"), list("findings", serdejson.Field{Kind: serdejson.Struct, Schema: &findingSchema}, true), {Name: "fallback", Kind: serdejson.Bool, Default: true}, {Name: "lens", Kind: serdejson.String, Default: true}, list("lens_slugs", serdejson.Field{Kind: serdejson.String}, true)}}

func decodeDTO(raw []byte, schema serdejson.Schema, out any) error {
	m, e := serdejson.Parse(raw, schema)
	if e != nil {
		return e
	}
	if err := serdejson.ProjectUnitEnums(m, schema); err != nil {
		return err
	}
	b, e2 := json.Marshal(m)
	if e2 != nil {
		return e2
	}
	return json.Unmarshal(b, out)
}
func (a *AgentConfig) UnmarshalJSON(raw []byte) error {
	type plain AgentConfig
	p := plain{Providers: []string{}}
	if e := decodeDTO(raw, agentConfigSchema, &p); e != nil {
		return e
	}
	*a = AgentConfig(p)
	return nil
}
func (c *Config) UnmarshalJSON(raw []byte) error {
	type plain Config
	p := plain{CustomPresets: []AgentConfig{}}
	if e := decodeDTO(raw, configSchema, &p); e != nil {
		return e
	}
	*c = Config(p)
	return nil
}
func (a *AgentState) UnmarshalJSON(raw []byte) error {
	type plain AgentState
	p := plain{Findings: []Finding{}, LensSlugs: []string{}}
	if e := decodeDTO(raw, agentStateSchema, &p); e != nil {
		return e
	}
	*a = AgentState(p)
	return nil
}
func (f *Finding) UnmarshalJSON(raw []byte) error {
	type plain Finding
	var p plain
	if e := decodeDTO(raw, findingSchema, &p); e != nil {
		return e
	}
	*f = Finding(p)
	return nil
}

// Source Vec fields always serialize as arrays, including a Go zero value.
func (a AgentConfig) MarshalJSON() ([]byte, error) {
	type plain AgentConfig
	p := plain(a)
	if p.Providers == nil {
		p.Providers = []string{}
	}
	return orderedjson.Marshal(p)
}
func (a AgentState) MarshalJSON() ([]byte, error) {
	type plain AgentState
	p := plain(a)
	if p.Findings == nil {
		p.Findings = []Finding{}
	}
	return orderedjson.Marshal(p)
}
