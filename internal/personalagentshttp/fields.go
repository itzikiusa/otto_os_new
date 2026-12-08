package personalagentshttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/personalagentsrepo"
	"otto/internal/serdejson"
)

func str(name string, required bool) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Required: required}
}
func opt(name string, kind serdejson.Kind, def bool) serdejson.Field {
	return serdejson.Field{Name: name, Kind: kind, Nullable: true, Default: def}
}

var createAgentSchema = serdejson.Schema{Name: "CreateAgentReq", Fields: []serdejson.Field{str("name", true), opt("avatar", serdejson.String, true), opt("soul_md", serdejson.String, true), opt("provider", serdejson.String, true), opt("model", serdejson.String, true), opt("cwd", serdejson.String, true), opt("browser", serdejson.Bool, true), opt("delivery", serdejson.Value, true), {Name: "enabled", Kind: serdejson.Bool, Default: true}, opt("primary", serdejson.Bool, true)}}
var updateAgentSchema = serdejson.Schema{Name: "UpdateAgentReq", Fields: []serdejson.Field{opt("name", serdejson.String, false), opt("avatar", serdejson.String, false), opt("soul_md", serdejson.String, false), opt("provider", serdejson.String, false), opt("model", serdejson.String, false), opt("cwd", serdejson.String, false), opt("browser", serdejson.Bool, false), opt("delivery", serdejson.Value, false), opt("enabled", serdejson.Bool, false)}}
var createScheduleSchema = serdejson.Schema{Name: "CreateScheduleReq", Fields: []serdejson.Field{opt("idempotency_key", serdejson.String, true), {Name: "schedule", Kind: serdejson.Value, Required: true, Nullable: true}, opt("timezone", serdejson.String, true), {Name: "directive", Kind: serdejson.String, Default: true}, {Name: "enabled", Kind: serdejson.Bool, Default: true}, opt("permission", serdejson.String, true)}}
var updateScheduleSchema = serdejson.Schema{Name: "UpdateScheduleReq", Fields: []serdejson.Field{opt("schedule", serdejson.Value, false), opt("timezone", serdejson.String, false), opt("directive", serdejson.String, false), opt("enabled", serdejson.Bool, false), opt("permission", serdejson.String, false)}}
var saveDocumentSchema = serdejson.Schema{Name: "SaveDocumentReq", Fields: []serdejson.Field{str("content", true), str("version", true)}}
var roomSchema = serdejson.Schema{Name: "RoomReq", Fields: []serdejson.Field{str("name", true)}}
var memberSchema = serdejson.Schema{Name: "MemberReq", Fields: []serdejson.Field{str("agent_id", true)}}
var postMessageSchema = serdejson.Schema{Name: "PostMessageReq", Fields: []serdejson.Field{str("text", true), opt("session_id", serdejson.String, true)}}
var runSchema = serdejson.Schema{Name: "RunReq", Fields: []serdejson.Field{opt("schedule_id", serdejson.String, true)}}
var resetSchema = serdejson.Schema{Name: "ResetReq", Fields: []serdejson.Field{str("confirm", true)}}
var memoryEditSchema = serdejson.Schema{Name: "EditMemoryReq", Fields: []serdejson.Field{str("version", true), {Name: "line", Kind: serdejson.Usize, Required: true}, str("raw", true), opt("text", serdejson.String, true)}}
var proactiveSchema = serdejson.Schema{Name: "ProactiveConfig", Fields: []serdejson.Field{{Name: "enabled", Kind: serdejson.Bool, Default: true}, {Name: "runs_per_day", Kind: serdejson.Uint32, Default: true}, {Name: "max_minutes", Kind: serdejson.Uint32, Default: true}}}
var goalSchema = serdejson.Schema{Name: "GoalIn", Fields: []serdejson.Field{opt("id", serdejson.String, true), {Name: "text", Kind: serdejson.String, Default: true}, opt("enabled", serdejson.Bool, true)}}
var ruleSchema = serdejson.Schema{Name: "RuleIn", Fields: []serdejson.Field{opt("id", serdejson.String, true), {Name: "text", Kind: serdejson.String, Default: true}}}
var saveAutonomySchema = serdejson.Schema{Name: "SaveAutonomyReq", Fields: []serdejson.Field{{Name: "proactive", Kind: serdejson.Struct, Default: true, Nullable: true, Schema: &proactiveSchema}, {Name: "goals", Kind: serdejson.Array, Default: true, Nullable: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &goalSchema}}, {Name: "rules", Kind: serdejson.Array, Default: true, Nullable: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &ruleSchema}}, opt("primary", serdejson.Bool, true)}}

func stringValue(m map[string]json.RawMessage, k, otherwise string) string {
	if s := httpjson.StringField(m, k); s != nil {
		return *s
	}
	return otherwise
}
func boolValue(m map[string]json.RawMessage, k string, otherwise bool) bool {
	if v := httpjson.BoolField(m, k); v != nil {
		return *v
	}
	return otherwise
}
func agentUpdate(m map[string]json.RawMessage) updateAgentReq {
	return updateAgentReq{Name: httpjson.StringField(m, "name"), Avatar: httpjson.StringField(m, "avatar"), SoulMD: httpjson.StringField(m, "soul_md"), Provider: httpjson.StringField(m, "provider"), Model: httpjson.StringField(m, "model"), CWD: httpjson.StringField(m, "cwd"), Browser: httpjson.BoolField(m, "browser"), Delivery: optionalRaw(m, "delivery"), Enabled: httpjson.BoolField(m, "enabled")}
}
func decodeAutonomy(m map[string]json.RawMessage) (saveAutonomyReq, error) {
	r := saveAutonomyReq{Primary: httpjson.BoolField(m, "primary")}
	if p := optionalRaw(m, "proactive"); p != nil {
		var v personalagentsrepo.ProactiveConfig
		if e := v.UnmarshalJSON(*p); e != nil {
			return r, e
		}
		r.Proactive = &v
	}
	visit := func(raw []byte, s serdejson.Schema, f func(map[string]json.RawMessage)) error {
		_, e := serdejson.ParseField(raw, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Decode: func(b []byte) (int, *serdejson.Error) {
			v, n, e := serdejson.DecodePrefix(b, s)
			if e == nil {
				f(v)
			}
			return n, e
		}}})
		if e != nil {
			return e
		}
		return nil
	}
	if p := optionalRaw(m, "goals"); p != nil {
		v := []goalIn{}
		if e := visit(*p, goalSchema, func(m map[string]json.RawMessage) {
			v = append(v, goalIn{ID: httpjson.StringField(m, "id"), Text: stringValue(m, "text", ""), Enabled: httpjson.BoolField(m, "enabled")})
		}); e != nil {
			return r, e
		}
		r.Goals = &v
	}
	if p := optionalRaw(m, "rules"); p != nil {
		v := []ruleIn{}
		if e := visit(*p, ruleSchema, func(m map[string]json.RawMessage) {
			v = append(v, ruleIn{ID: httpjson.StringField(m, "id"), Text: stringValue(m, "text", "")})
		}); e != nil {
			return r, e
		}
		r.Rules = &v
	}
	return r, nil
}
func decode(w http.ResponseWriter, r *http.Request, s serdejson.Schema) (map[string]json.RawMessage, bool) {
	return httpjson.Decode(w, r, s)
}
func httpString(m map[string]json.RawMessage, k string) *string { return httpjson.StringField(m, k) }
