package assistanthttp

import (
	"encoding/json"
	"otto/internal/httpjson"
)

func opt(name string, kind httpjson.Kind) httpjson.Field {
	return httpjson.Field{Name: name, Kind: kind, Nullable: true, Default: true}
}
func required(name string, kind httpjson.Kind) httpjson.Field {
	return httpjson.Field{Name: name, Kind: kind, Required: true}
}
func boolean(name string) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.Bool, Default: true}
}
func stringsField(name string) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.Array, Default: true, Element: &httpjson.Field{Kind: httpjson.String}}
}

var schemas = map[string]httpjson.Schema{
	"create-thread": {Name: "CreateThreadReq", Fields: []httpjson.Field{opt("title", httpjson.String), opt("space_slot", httpjson.Int64), opt("provider", httpjson.String), opt("model", httpjson.String), opt("account_id", httpjson.String), opt("incognito", httpjson.Bool)}},
	"update-thread": {Name: "UpdateThreadReq", Fields: []httpjson.Field{opt("title", httpjson.String), opt("space_slot", httpjson.Int64)}},
	"send":          {Name: "SendReq", Fields: []httpjson.Field{required("text", httpjson.String), stringsField("attachment_ids"), opt("origin", httpjson.String), boolean("voice")}},
	"attachment":    {Name: "AttachmentReq", Fields: []httpjson.Field{required("name", httpjson.String), required("content_base64", httpjson.String), opt("mime", httpjson.String)}},
	"route":         {Name: "RouteReq", Fields: []httpjson.Field{{Name: "provider", Kind: httpjson.String, Nullable: true}, opt("model", httpjson.String), opt("account_id", httpjson.String)}},
	"delegate":      {Name: "DelegateReq", Fields: []httpjson.Field{required("agent_id", httpjson.String), required("directive", httpjson.String)}},
	"preview":       {Name: "PreviewReq", Fields: []httpjson.Field{required("text", httpjson.String), opt("thread_id", httpjson.String), boolean("voice")}},
	"create-task":   {Name: "CreateTaskReq", Fields: []httpjson.Field{required("kind", httpjson.String), required("title", httpjson.String), opt("detail", httpjson.String), opt("thread_id", httpjson.String), opt("run_at", httpjson.String), opt("timezone", httpjson.String), opt("origin", httpjson.String)}},
	"action":        {Name: "DecisionReq", Fields: []httpjson.Field{opt("reason", httpjson.String), opt("answer", httpjson.String), boolean("always_allow"), opt("provider", httpjson.String)}},
	"profile":       {Name: "PutMemoryReq", Fields: []httpjson.Field{{Name: "profile", Kind: httpjson.Struct, Required: true, Schema: &httpjson.Schema{Name: "ProfileSave", Fields: []httpjson.Field{required("content", httpjson.String), required("version", httpjson.String)}}}}},
	"add-memory":    {Name: "AddMemoryReq", Fields: []httpjson.Field{required("text", httpjson.String), opt("kind", httpjson.String), stringsField("tags")}},
	"undo":          {Name: "UndoReq", Fields: []httpjson.Field{required("undo_token", httpjson.String)}},
	"forget":        {Name: "ForgetReq", Fields: []httpjson.Field{required("query", httpjson.String), opt("thread_id", httpjson.String)}},
}

func str(m map[string]json.RawMessage, k string) string {
	p := httpjson.StringField(m, k)
	if p == nil {
		return ""
	}
	return *p
}
func boolValue(m map[string]json.RawMessage, k string) bool {
	p := httpjson.BoolField(m, k)
	return p != nil && *p
}
func intPtr(m map[string]json.RawMessage, k string) *int64 {
	raw, ok := m[k]
	if !ok || string(raw) == "null" {
		return nil
	}
	var v int64
	_ = json.Unmarshal(raw, &v)
	return &v
}
func array(m map[string]json.RawMessage, k string) []string {
	v := []string{}
	_ = json.Unmarshal(m[k], &v)
	return v
}
func into(m map[string]json.RawMessage, v any) { raw, _ := json.Marshal(m); _ = json.Unmarshal(raw, v) }
