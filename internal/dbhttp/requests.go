package dbhttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
)

func uintField(name string) httpjson.Field {
	kind := httpjson.Uint64
	if name == "max_rows" {
		kind = httpjson.Usize
	}
	return httpjson.Field{Name: name, Kind: kind, Nullable: true, Default: true}
}

var queryRequestSchema = httpjson.Schema{Name: "QueryRequest", Fields: []httpjson.Field{
	{Name: "statement", Kind: httpjson.String, Required: true}, uintField("max_rows"), {Name: "params", Kind: httpjson.Value, Nullable: true, Default: true},
	{Name: "node", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "explain", Kind: httpjson.Bool, Default: true}, {Name: "confirm_write", Kind: httpjson.Bool, Default: true},
	{Name: "query_id", Kind: httpjson.String, Nullable: true, Default: true}, uintField("timeout_ms"), {Name: "mask", Kind: httpjson.Bool, Nullable: true, Default: true}, uintField("offset"),
	{Name: "cursor", Kind: httpjson.Value, Nullable: true, Default: true}, {Name: "read_only", Kind: httpjson.Bool, Default: true},
}}

func decodeRequest(w http.ResponseWriter, r *http.Request, schema httpjson.Schema, destination any) bool {
	fields, accepted := httpjson.Decode(w, r, schema)
	if !accepted {
		return false
	}
	for _, field := range schema.Fields {
		if field.Kind == httpjson.Enum {
			if raw, exists := fields[field.Name]; exists && string(raw) != "null" {
				name, e := serdejson.ParseEnum(raw, field.Variants)
				if e != nil {
					httpjson.Text(w, 422, e.Error())
					return false
				}
				fields[field.Name], _ = json.Marshal(name)
			}
		}
	}
	canonical, e := json.Marshal(fields)
	if e == nil {
		e = json.Unmarshal(canonical, destination)
	}
	if e != nil {
		httpjson.Text(w, 422, "Failed to deserialize the JSON body into the target type: "+e.Error())
		return false
	}
	return true
}
