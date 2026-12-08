package apiclienthttp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
)

func field(name string, kind httpjson.Kind, required, nullable bool) httpjson.Field {
	return httpjson.Field{Name: name, Kind: kind, Required: required, Default: !required, Nullable: nullable}
}
func schema(name string) httpjson.Schema {
	fields := []httpjson.Field{}
	switch name {
	case "ImportCurlReq":
		fields = []httpjson.Field{field("curl", httpjson.String, true, false)}
	case "UpsertApiCollectionReq":
		fields = []httpjson.Field{field("name", httpjson.String, true, false), field("parent_id", httpjson.String, false, true)}
	case "UpsertApiRequestReq", "ExecuteApiReq":
		if name == "UpsertApiRequestReq" {
			fields = append(fields, field("collection_id", httpjson.String, false, true), field("name", httpjson.String, true, false))
		}
		fields = append(fields, field("method", httpjson.String, true, false), field("url", httpjson.String, true, false), field("headers", httpjson.Value, false, true), field("query", httpjson.Value, false, true), field("body_mode", httpjson.String, false, false), field("body", httpjson.String, false, false), field("auth", httpjson.Value, false, true))
		if name == "UpsertApiRequestReq" {
			fields = append(fields, field("ssh_connection_id", httpjson.String, false, true), field("extras", httpjson.Value, false, true))
		} else {
			timeout := field("timeout_ms", httpjson.Value, false, true)
			timeout.Validate = func(raw json.RawMessage) error {
				var n uint64
				if json.Unmarshal(raw, &n) != nil {
					return fmt.Errorf("expected u64")
				}
				return nil
			}
			fields = append(fields, field("environment_id", httpjson.String, false, true), timeout, field("follow_redirects", httpjson.Bool, false, true), field("verify_ssl", httpjson.Bool, false, true), field("vars", httpjson.Value, false, true), field("ssh_connection_id", httpjson.String, false, true), field("confirm_new_host", httpjson.Bool, false, false), field("debug_session_id", httpjson.String, false, true))
		}
	case "UpsertApiEnvironmentReq":
		keys := field("secret_keys", httpjson.Array, false, true)
		keys.Element = &httpjson.Field{Kind: httpjson.String}
		values := field("secret_values", httpjson.Value, false, false)
		values.Validate = func(raw json.RawMessage) error { _, e := serdejson.ParseStringMap(raw); return e }
		renames := values
		renames.Name = "secret_renames"
		fields = []httpjson.Field{field("name", httpjson.String, true, false), field("variables", httpjson.Value, false, true), keys, values, renames}
	case "UpsertApiAutomationReq":
		fields = []httpjson.Field{field("name", httpjson.String, true, false), field("steps", httpjson.Value, false, true)}
	}
	return httpjson.Schema{Name: name, Fields: fields}
}
func decode(w http.ResponseWriter, r *http.Request, name string, target any) bool {
	fields, ok := httpjson.Decode(w, r, schema(name))
	if !ok {
		return false
	}
	raw, e := json.Marshal(fields)
	if e == nil {
		e = json.Unmarshal(raw, target)
	}
	if e != nil {
		httpjson.Text(w, 422, "Failed to deserialize the JSON body into the target type: "+e.Error())
		return false
	}
	return true
}
