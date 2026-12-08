package access

import (
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/serdejson"
)

func textField(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Required: true}
}
func optionalText(name string, defaulted bool) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Nullable: true, Default: defaulted}
}
func enumField(name string, variants ...string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.Enum, Required: true, Variants: variants}
}
func resourceKindField(name string) serdejson.Field {
	return enumField(name, "connection", "mcp_server", "aws_account", "k8s_cluster")
}
func dateField(name string) serdejson.Field {
	f := textField(name)
	f.Validate = func(raw json.RawMessage) error { var t chronotime.Time; return json.Unmarshal(raw, &t) }
	return f
}
func stringArray(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}
}
func ResourceRefSchema() serdejson.Schema {
	return serdejson.Schema{Name: "ResourceRef", Fields: []serdejson.Field{resourceKindField("kind"), textField("id"), optionalText("child", false)}}
}
func AccessRuleSchema() serdejson.Schema {
	children := stringArray("children")
	children.Required = false
	children.Nullable = true
	return serdejson.Schema{Name: "AccessRule", Fields: []serdejson.Field{textField("id"), enumField("subject_kind", "user", "group"), textField("subject_id"), enumField("effect", "allow", "deny"), stringArray("operations"), children, stringArray("grantable_operations"), optionalText("credential_connection_id", true)}}
}
func AccessPolicySchema() serdejson.Schema {
	rule := AccessRuleSchema()
	return serdejson.Schema{Name: "AccessPolicy", Fields: []serdejson.Field{resourceKindField("kind"), textField("resource_id"), enumField("mode", "legacy", "enforced"), {Name: "revision", Kind: serdejson.Int64, Required: true}, {Name: "rules", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &rule}}}}
}
func AccessActorSchema() serdejson.Schema {
	return serdejson.Schema{Name: "AccessActor", Fields: []serdejson.Field{textField("real_user_id"), optionalText("effective_user_id", false)}}
}
func AccessGroupSchema() serdejson.Schema {
	return serdejson.Schema{Name: "AccessGroup", Fields: []serdejson.Field{textField("id"), textField("name"), optionalText("description", false), dateField("created_at"), dateField("updated_at")}}
}
func AccessRoleSchema() serdejson.Schema {
	return serdejson.Schema{Name: "AccessRole", Fields: []serdejson.Field{textField("id"), textField("name"), optionalText("description", false), resourceKindField("kind"), stringArray("operations"), stringArray("grantable_operations"), dateField("created_at"), dateField("updated_at")}}
}
func AccessDecisionSchema() serdejson.Schema {
	return serdejson.Schema{Name: "AccessDecision", Fields: []serdejson.Field{{Name: "allowed", Kind: serdejson.Bool, Required: true}, textField("reason"), stringArray("matched_rule_ids"), enumField("mode", "legacy", "enforced")}}
}
func decodeModel(data []byte, schema serdejson.Schema, fields map[string]any) error {
	values, e := serdejson.Parse(data, schema)
	if e != nil {
		return e
	}
	for key, target := range fields {
		if raw, ok := values[key]; ok {
			if e := json.Unmarshal(raw, target); e != nil {
				return e
			}
		}
	}
	return nil
}
func (r *ResourceRef) UnmarshalJSON(data []byte) error {
	var v ResourceRef
	if e := decodeModel(data, ResourceRefSchema(), map[string]any{"kind": &v.Kind, "id": &v.ID, "child": &v.Child}); e != nil {
		return e
	}
	*r = v
	return nil
}
func (r *AccessRule) UnmarshalJSON(data []byte) error {
	var v AccessRule
	if e := decodeModel(data, AccessRuleSchema(), map[string]any{"id": &v.ID, "subject_kind": &v.SubjectKind, "subject_id": &v.SubjectID, "effect": &v.Effect, "operations": &v.Operations, "children": &v.Children, "grantable_operations": &v.GrantableOperations, "credential_connection_id": &v.CredentialConnectionID}); e != nil {
		return e
	}
	*r = v
	return nil
}
func (p *AccessPolicy) UnmarshalJSON(data []byte) error {
	var v AccessPolicy
	if e := decodeModel(data, AccessPolicySchema(), map[string]any{"kind": &v.Kind, "resource_id": &v.ResourceID, "mode": &v.Mode, "revision": &v.Revision, "rules": &v.Rules}); e != nil {
		return e
	}
	*p = v
	return nil
}
func (a *AccessActor) UnmarshalJSON(data []byte) error {
	var v AccessActor
	if e := decodeModel(data, AccessActorSchema(), map[string]any{"real_user_id": &v.RealUserID, "effective_user_id": &v.EffectiveUserID}); e != nil {
		return e
	}
	*a = v
	return nil
}
func (g *AccessGroup) UnmarshalJSON(data []byte) error {
	var v AccessGroup
	if e := decodeModel(data, AccessGroupSchema(), map[string]any{"id": &v.ID, "name": &v.Name, "description": &v.Description, "created_at": &v.CreatedAt, "updated_at": &v.UpdatedAt}); e != nil {
		return e
	}
	*g = v
	return nil
}
func (r *AccessRole) UnmarshalJSON(data []byte) error {
	var v AccessRole
	if e := decodeModel(data, AccessRoleSchema(), map[string]any{"id": &v.ID, "name": &v.Name, "description": &v.Description, "kind": &v.Kind, "operations": &v.Operations, "grantable_operations": &v.GrantableOperations, "created_at": &v.CreatedAt, "updated_at": &v.UpdatedAt}); e != nil {
		return e
	}
	*r = v
	return nil
}
func (d *AccessDecision) UnmarshalJSON(data []byte) error {
	var v AccessDecision
	if e := decodeModel(data, AccessDecisionSchema(), map[string]any{"allowed": &v.Allowed, "reason": &v.Reason, "matched_rule_ids": &v.MatchedRuleIDs, "mode": &v.Mode}); e != nil {
		return e
	}
	*d = v
	return nil
}
