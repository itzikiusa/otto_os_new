package connectionsrepo

import (
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/serdejson"
)

func validateTime(raw json.RawMessage) error { var v chronotime.Time; return json.Unmarshal(raw, &v) }

var connectionSchema = serdejson.Schema{Name: "Connection", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true},
	{Name: "workspace_id", Kind: serdejson.String, Nullable: true},
	{Name: "name", Kind: serdejson.String, Required: true},
	{Name: "kind", Kind: serdejson.Enum, Required: true, Variants: []string{"ssh", "mysql", "redis", "mongodb", "clickhouse", "postgres", "custom"}},
	{Name: "params", Kind: serdejson.Value, Required: true},
	{Name: "secret_ref", Kind: serdejson.String, Nullable: true},
	{Name: "first_command", Kind: serdejson.String, Nullable: true},
	{Name: "section_id", Kind: serdejson.String, Nullable: true},
	{Name: "environment", Kind: serdejson.Enum, Default: true, Variants: []string{"dev", "staging", "prod"}},
	{Name: "read_only", Kind: serdejson.Bool, Default: true},
	{Name: "created_by", Kind: serdejson.String, Required: true},
	{Name: "created_at", Kind: serdejson.String, Required: true, Validate: validateTime},
	{Name: "last_opened_at", Kind: serdejson.String, Nullable: true, Validate: validateTime},
	{Name: "pinned", Kind: serdejson.Bool, Default: true},
}}
