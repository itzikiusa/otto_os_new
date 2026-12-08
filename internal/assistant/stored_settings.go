package assistant

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

var targetsSchema = serdejson.Schema{Name: "Targets", Fields: []serdejson.Field{{Name: "chat", Kind: serdejson.Struct, Schema: &targetSchema, Required: true}, {Name: "code", Kind: serdejson.Struct, Schema: &targetSchema, Required: true}, {Name: "hard", Kind: serdejson.Struct, Schema: &targetSchema, Required: true}, {Name: "voice", Kind: serdejson.Struct, Schema: &targetSchema, Required: true}}}
var settingsSchema = serdejson.Schema{Name: "RoutingSettings", Fields: []serdejson.Field{{Name: "targets", Kind: serdejson.Struct, Schema: &targetsSchema, Default: true}, {Name: "extra_keywords", Kind: serdejson.Struct, Schema: &keywordSchema, Default: true}, {Name: "auto_failover", Kind: serdejson.Bool, Default: true}, {Name: "memory_approval", Kind: serdejson.Bool, Default: true}, {Name: "updated_at", Kind: serdejson.String, Nullable: true, Default: true}}}

func parseStoredSettings(raw json.RawMessage) (RoutingSettings, error) {
	fields, e := serdejson.ParseContent(raw, settingsSchema)
	if e != nil {
		return RoutingSettings{}, e
	}
	out := DefaultRoutingSettings()
	if raw, ok := fields["targets"]; ok {
		values, e := serdejson.ParseContent(raw, targetsSchema)
		if e != nil {
			return out, e
		}
		for _, pair := range []struct {
			key    string
			target *RouteTarget
		}{{"chat", &out.Targets.Chat}, {"code", &out.Targets.Code}, {"hard", &out.Targets.Hard}, {"voice", &out.Targets.Voice}} {
			v, e := orderedjson.Decode(values[pair.key])
			if e != nil {
				return out, e
			}
			target, e := parseTarget(v)
			if e != nil {
				return out, e
			}
			*pair.target = target
		}
	}
	if raw, ok := fields["extra_keywords"]; ok {
		v, e := orderedjson.Decode(raw)
		if e != nil {
			return out, e
		}
		out.ExtraKeywords, e = parseKeywords(v)
		if e != nil {
			return out, e
		}
	}
	for _, f := range []struct {
		key    string
		target any
	}{{"auto_failover", &out.AutoFailover}, {"memory_approval", &out.MemoryApproval}, {"updated_at", &out.UpdatedAt}} {
		if raw, ok := fields[f.key]; ok {
			if e := json.Unmarshal(raw, f.target); e != nil {
				return out, e
			}
		}
	}
	return out, nil
}

var limitStateSchema = serdejson.Schema{Name: "LimitState", Fields: []serdejson.Field{{Name: "provider", Kind: serdejson.String, Required: true}, {Name: "account_id", Kind: serdejson.String, Nullable: true}, {Name: "limited", Kind: serdejson.Bool, Required: true}, {Name: "until", Kind: serdejson.String, Nullable: true}, {Name: "message", Kind: serdejson.String, Required: true}, {Name: "source", Kind: serdejson.String, Required: true}, {Name: "detected_at", Kind: serdejson.String, Required: true}}}

func parseStoredLimits(raw json.RawMessage) ([]LimitState, error) {
	wrapped, _ := json.Marshal(map[string]json.RawMessage{"rows": raw})
	fields, e := serdejson.ParseContent(wrapped, serdejson.Schema{Name: "__limits", Fields: []serdejson.Field{{Name: "rows", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &limitStateSchema}}}})
	if e != nil {
		return nil, e
	}
	var rows []json.RawMessage
	if e := json.Unmarshal(fields["rows"], &rows); e != nil {
		return nil, e
	}
	out := make([]LimitState, 0, len(rows))
	for _, raw := range rows {
		f, e := serdejson.ParseContent(raw, limitStateSchema)
		if e != nil {
			return nil, e
		}
		var v LimitState
		for _, field := range []struct {
			key    string
			target any
		}{{"provider", &v.Provider}, {"account_id", &v.AccountID}, {"limited", &v.Limited}, {"until", &v.Until}, {"message", &v.Message}, {"source", &v.Source}, {"detected_at", &v.DetectedAt}} {
			if b, ok := f[field.key]; ok {
				if e := json.Unmarshal(b, field.target); e != nil {
					return nil, e
				}
			}
		}
		out = append(out, v)
	}
	return out, nil
}
