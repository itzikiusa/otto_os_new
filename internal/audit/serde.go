package audit

import (
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/serdejson"
)

func validateTime(raw json.RawMessage) error { var v chronotime.Time; return json.Unmarshal(raw, &v) }

var entrySchema = serdejson.Schema{Name: "AuditEntry", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true}, {Name: "ts", Kind: serdejson.String, Required: true, Validate: validateTime},
	{Name: "user_id", Kind: serdejson.String, Nullable: true}, {Name: "action", Kind: serdejson.String, Required: true},
	{Name: "target", Kind: serdejson.String, Nullable: true}, {Name: "detail", Kind: serdejson.Value, Nullable: true}, {Name: "ip", Kind: serdejson.String, Nullable: true},
}}
var querySchema = serdejson.Schema{Name: "AuditLogQuery", Fields: []serdejson.Field{
	{Name: "from", Kind: serdejson.String, Nullable: true, Validate: validateTime}, {Name: "to", Kind: serdejson.String, Nullable: true, Validate: validateTime},
	{Name: "action", Kind: serdejson.String, Nullable: true}, {Name: "user_id", Kind: serdejson.String, Nullable: true}, {Name: "limit", Kind: serdejson.Int64, Nullable: true}, {Name: "offset", Kind: serdejson.Int64, Nullable: true},
}}

func (e *AuditEntry) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, entrySchema)
	if err != nil {
		return err
	}
	data, error := json.Marshal(fields)
	if error != nil {
		return error
	}
	type plain AuditEntry
	var v plain
	if error = json.Unmarshal(data, &v); error != nil {
		return error
	}
	*e = AuditEntry(v)
	return nil
}
func (q *AuditLogQuery) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, querySchema)
	if err != nil {
		return err
	}
	data, error := json.Marshal(fields)
	if error != nil {
		return error
	}
	type plain AuditLogQuery
	var v plain
	if error = json.Unmarshal(data, &v); error != nil {
		return error
	}
	*q = AuditLogQuery(v)
	return nil
}
