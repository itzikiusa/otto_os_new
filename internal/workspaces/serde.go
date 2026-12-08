package workspaces

import (
	"bytes"
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/serdejson"
)

func validateTime(raw json.RawMessage) error { var v chronotime.Time; return json.Unmarshal(raw, &v) }

var workspaceSchema = serdejson.Schema{Name: "Workspace", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true}, {Name: "name", Kind: serdejson.String, Required: true}, {Name: "root_path", Kind: serdejson.String, Required: true},
	{Name: "settings", Kind: serdejson.Value, Required: true}, {Name: "archived", Kind: serdejson.Bool, Required: true}, {Name: "created_at", Kind: serdejson.String, Required: true, Validate: validateTime},
}}
var roleField = serdejson.Field{Name: "role", Kind: serdejson.Enum, Required: true, Variants: []string{"viewer", "editor", "admin"}}
var memberSchema = serdejson.Schema{Name: "Member", Fields: []serdejson.Field{{Name: "user_id", Kind: serdejson.String, Required: true}, {Name: "username", Kind: serdejson.String, Required: true}, {Name: "display_name", Kind: serdejson.String, Required: true}, roleField}}
var setMemberSchema = serdejson.Schema{Name: "SetMemberEntry", Fields: []serdejson.Field{{Name: "user_id", Kind: serdejson.String, Required: true}, roleField}}
var contextSchema = serdejson.Schema{Name: "UpdateWorkspaceContextReq", Fields: []serdejson.Field{
	{Name: "skills", Kind: serdejson.Array, Nullable: true, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "soul", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "extra_context_md", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "include_memory", Kind: serdejson.Bool, Nullable: true, Default: true}, {Name: "include_repo_map", Kind: serdejson.Bool, Nullable: true, Default: true},
	{Name: "goal_md", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "memory_md", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "decisions_md", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "references", Kind: serdejson.Array, Nullable: true, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "artifacts", Kind: serdejson.Array, Nullable: true, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "context_version", Kind: serdejson.Int64, Nullable: true, Default: true},
}}

func decodedModel(raw []byte, schema serdejson.Schema, dst any) error {
	fields, err := serdejson.Parse(raw, schema)
	if err != nil {
		return err
	}
	data, e := json.Marshal(fields)
	if e != nil {
		return e
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode(dst)
}
func (w *Workspace) UnmarshalJSON(raw []byte) error {
	type plain Workspace
	var v plain
	if e := decodedModel(raw, workspaceSchema, &v); e != nil {
		return e
	}
	*w = Workspace(v)
	return nil
}
func (m *Member) UnmarshalJSON(raw []byte) error {
	type plain Member
	var v plain
	if e := decodedModel(raw, memberSchema, &v); e != nil {
		return e
	}
	*m = Member(v)
	return nil
}
func (m *SetMemberEntry) UnmarshalJSON(raw []byte) error {
	type plain SetMemberEntry
	var v plain
	if e := decodedModel(raw, setMemberSchema, &v); e != nil {
		return e
	}
	*m = SetMemberEntry(v)
	return nil
}

// Serde flatten uses a map visitor and Content for unknown values, unlike the
// IgnoredAny visitor of the other plain structs. Keep its acceptance rules.
func (w *WorkspaceWithRole) UnmarshalJSON(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("expected struct WorkspaceWithRole as a map")
	}
	if _, e := serdejson.ParseValue(raw); e != nil {
		return e
	}
	fields := append([]serdejson.Field(nil), workspaceSchema.Fields...)
	fields = append(fields, serdejson.Field{Name: "my_role", Kind: serdejson.Enum, Required: true, Variants: []string{"viewer", "editor", "admin"}})
	values, e := serdejson.Parse(raw, serdejson.Schema{Name: "WorkspaceWithRole", Fields: fields})
	if e != nil {
		return e
	}
	data, err := json.Marshal(values)
	if err != nil {
		return err
	}
	var workspace Workspace
	if err = json.Unmarshal(data, &workspace); err != nil {
		return err
	}
	var role Role
	if err = json.Unmarshal(values["my_role"], &role); err != nil {
		return err
	}
	*w = WorkspaceWithRole{Workspace: workspace, MyRole: role}
	return nil
}
