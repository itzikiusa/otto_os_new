package budget

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strconv"
)

var workspaceSchema = serdejson.Schema{Name: "WorkspaceBudget", Fields: []serdejson.Field{{Name: "workspace_id", Kind: serdejson.String, Required: true}, {Name: "monthly_usd", Kind: serdejson.Float64, Required: true}}}
var providerSchema = serdejson.Schema{Name: "ProviderBudget", Fields: []serdejson.Field{{Name: "provider", Kind: serdejson.String, Required: true}, {Name: "monthly_usd", Kind: serdejson.Float64, Required: true}}}
var configSchema = serdejson.Schema{Name: "UsageBudgetConfig", Fields: []serdejson.Field{
	{Name: "enforce", Kind: serdejson.Bool, Default: true}, {Name: "block_on_exceed", Kind: serdejson.Bool, Default: true}, {Name: "window_days", Kind: serdejson.Uint32, Default: true},
	{Name: "workspaces", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &workspaceSchema}},
	{Name: "providers", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &providerSchema}},
}}

func selected(fields map[string]json.RawMessage, target any) error {
	raw, e := json.Marshal(fields)
	if e != nil {
		return e
	}
	return json.Unmarshal(raw, target)
}
func (w *WorkspaceBudget) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, workspaceSchema)
	if e != nil {
		return e
	}
	number, failure := serdejson.NormalizeNumber(string(fields["monthly_usd"]))
	if failure != nil {
		return failure
	}
	fields["monthly_usd"] = json.RawMessage(number)
	type plain WorkspaceBudget
	var v plain
	if e := selected(fields, &v); e != nil {
		return e
	}
	*w = WorkspaceBudget(v)
	return nil
}
func (p *ProviderBudget) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, providerSchema)
	if e != nil {
		return e
	}
	number, failure := serdejson.NormalizeNumber(string(fields["monthly_usd"]))
	if failure != nil {
		return failure
	}
	fields["monthly_usd"] = json.RawMessage(number)
	type plain ProviderBudget
	var v plain
	if e := selected(fields, &v); e != nil {
		return e
	}
	*p = ProviderBudget(v)
	return nil
}
func (c *Config) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, configSchema)
	if e != nil {
		return e
	}
	type plain Config
	var v plain
	if e := selected(fields, &v); e != nil {
		return e
	}
	*c = Config(v)
	return nil
}
func decodeStored(raw []byte) (Config, error) {
	value, e := orderedjson.Decode(raw)
	if e != nil {
		return Config{}, e
	}
	_, failure := serdejson.ParseContentValue(value, configSchema)
	if failure != nil {
		return Config{}, failure
	}
	// The source from_value visitor consumes the already materialized f64.
	// ParseContentValue validates shape/types; never reparse its reserialized
	// numeric lexemes to choose the stored bits a second time.
	c := Config{}
	if v := contentMember(value, "enforce", 0); v != nil {
		c.Enforce = v.(bool)
	}
	if v := contentMember(value, "block_on_exceed", 1); v != nil {
		c.BlockOnExceed = v.(bool)
	}
	if v := contentMember(value, "window_days", 2); v != nil {
		n, _ := strconv.ParseUint(string(v.(json.Number)), 10, 32)
		c.WindowDays = uint32(n)
	}
	if list, ok := contentMember(value, "workspaces", 3).([]any); ok {
		for _, v := range list {
			c.Workspaces = append(c.Workspaces, WorkspaceBudget{contentMember(v, "workspace_id", 0).(string), contentFloat(contentMember(v, "monthly_usd", 1))})
		}
	}
	if list, ok := contentMember(value, "providers", 4).([]any); ok {
		for _, v := range list {
			c.Providers = append(c.Providers, ProviderBudget{contentMember(v, "provider", 0).(string), contentFloat(contentMember(v, "monthly_usd", 1))})
		}
	}
	return c, nil
}
func contentMember(value any, key string, index int) any {
	switch v := value.(type) {
	case *orderedjson.Object:
		item, _ := v.Get(key)
		return item
	case []any:
		if index < len(v) {
			return v[index]
		}
	}
	return nil
}
func contentFloat(value any) float64 {
	if v, ok := value.(float64); ok {
		return v
	}
	n, _ := strconv.ParseFloat(string(value.(json.Number)), 64)
	return n
}

func (w WorkspaceBudget) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		WorkspaceID string          `json:"workspace_id"`
		MonthlyUSD  json.RawMessage `json:"monthly_usd"`
	}{w.WorkspaceID, serdejson.MarshalFloat64(w.MonthlyUSD)})
}
func (p ProviderBudget) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Provider   string          `json:"provider"`
		MonthlyUSD json.RawMessage `json:"monthly_usd"`
	}{p.Provider, serdejson.MarshalFloat64(p.MonthlyUSD)})
}
func (c Config) MarshalJSON() ([]byte, error) { return c.CanonicalJSON() }
func (r Row) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Scope        string          `json:"scope"`
		Key          string          `json:"key"`
		Label        *string         `json:"label"`
		LimitUSD     json.RawMessage `json:"limit_usd"`
		SpentUSD     json.RawMessage `json:"spent_usd"`
		UsedFraction json.RawMessage `json:"used_fraction"`
		Warning      bool            `json:"warning"`
		Exceeded     bool            `json:"exceeded"`
	}{r.Scope, r.Key, r.Label, serdejson.MarshalFloat64(r.LimitUSD), serdejson.MarshalFloat64(r.SpentUSD), serdejson.MarshalFloat64(r.UsedFraction), r.Warning, r.Exceeded})
}

// CanonicalJSON is the source serde_json::to_string config fingerprint. Call
// this directly for sampler stamps: encoding/json.Marshal re-escapes HTML and
// Unicode separators even when a value implements json.Marshaler.
func (c Config) CanonicalJSON() ([]byte, error) {
	root := orderedjson.New()
	root.Set("enforce", c.Enforce)
	root.Set("block_on_exceed", c.BlockOnExceed)
	root.Set("window_days", c.WindowDays)
	ws := make([]any, 0, len(c.Workspaces))
	for _, cap := range c.Workspaces {
		o := orderedjson.New()
		o.Set("workspace_id", cap.WorkspaceID)
		o.Set("monthly_usd", cap.MonthlyUSD)
		ws = append(ws, o)
	}
	providers := make([]any, 0, len(c.Providers))
	for _, cap := range c.Providers {
		o := orderedjson.New()
		o.Set("provider", cap.Provider)
		o.Set("monthly_usd", cap.MonthlyUSD)
		providers = append(providers, o)
	}
	root.Set("workspaces", ws)
	root.Set("providers", providers)
	return orderedjson.Marshal(root)
}
