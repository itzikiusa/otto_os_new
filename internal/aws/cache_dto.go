package aws

import (
	"encoding/json"

	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

var identitySchema = serdejson.Schema{Name: "AwsIdentity", Fields: []serdejson.Field{
	{Name: "account", Kind: serdejson.String, Required: true}, {Name: "arn", Kind: serdejson.String, Required: true}, {Name: "user_id", Kind: serdejson.String, Required: true},
}}

func permissionField(name string, required bool) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.Enum, Required: required, Default: !required, Variants: []string{"allowed", "denied", "unknown"}}
}

var servicePermsSchema = serdejson.Schema{Name: "AwsServicePerms", Fields: []serdejson.Field{permissionField("s3", true), permissionField("sqs", true), permissionField("ec2", true), permissionField("athena", true), permissionField("eks", true), permissionField("rds", false)}}

func timestampField(name string, optional bool) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Required: !optional, Nullable: optional, Validate: func(raw json.RawMessage) error { var value chronotime.Time; return value.UnmarshalJSON(raw) }}
}

var permissionsSchema = serdejson.Schema{Name: "AwsPermissions", Fields: []serdejson.Field{
	timestampField("checked_at", false), {Name: "identity", Kind: serdejson.Struct, Schema: &identitySchema, Nullable: true, Default: true},
	{Name: "services", Kind: serdejson.Struct, Schema: &servicePermsSchema, Required: true}, {Name: "login_required", Kind: serdejson.Bool, Required: true},
}}

func optionalText(name string, defaulted bool) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Nullable: true, Default: defaulted}
}

var accountSchema = serdejson.Schema{Name: "AwsAccount", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true}, {Name: "name", Kind: serdejson.String, Required: true},
	{Name: "auth_mode", Kind: serdejson.Enum, Variants: []string{"profile", "access_keys"}, Required: true}, optionalText("profile", false),
	{Name: "region", Kind: serdejson.String, Required: true}, optionalText("access_key_id", true), optionalText("role_arn", true), optionalText("endpoint_url", true),
	{Name: "environment", Kind: serdejson.Enum, Variants: []string{"dev", "staging", "prod"}, Required: true}, optionalText("color", true),
	{Name: "identity", Kind: serdejson.Struct, Schema: &identitySchema, Nullable: true, Default: true}, {Name: "permissions", Kind: serdejson.Struct, Schema: &permissionsSchema, Nullable: true, Default: true},
	// session is skip_deserializing: it is unknown in a map and has no slot.
	optionalText("created_by", false), timestampField("created_at", false), timestampField("updated_at", false), timestampField("last_used_at", true),
}}

func materializeDTO(fields map[string]json.RawMessage, target any) error {
	raw, e := json.Marshal(fields)
	if e != nil {
		return e
	}
	return json.Unmarshal(raw, target)
}
func decodeTypedDTO(raw []byte, schema serdejson.Schema, target any) error {
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return e
	}
	return materializeDTO(fields, target)
}
func decodeValueDTO(raw []byte, schema serdejson.Schema, target any) error {
	// The persisted source column has already become Value before from_value:
	// validate/collapse duplicates once, retaining original insertion positions.
	value, e := orderedjson.Decode(raw)
	if e != nil {
		return e
	}
	fields, failure := serdejson.ParseContentValue(value, schema)
	if failure != nil {
		return failure
	}
	return materializeDTO(fields, target)
}
func decodeCachedIdentity(raw []byte) (*Identity, error) {
	type plain Identity
	var value plain
	if e := decodeValueDTO(raw, identitySchema, &value); e != nil {
		return nil, e
	}
	out := Identity(value)
	return &out, nil
}
func decodeCachedPermissions(raw []byte) (*Permissions, error) {
	type plain Permissions
	var value plain
	if e := decodeValueDTO(raw, permissionsSchema, &value); e != nil {
		return nil, e
	}
	out := Permissions(value)
	return &out, nil
}
