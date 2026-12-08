// Package accountsrepo persists owner-scoped provider subscription metadata.
// Provider-native credentials remain outside this repository and its models.
package accountsrepo

import (
	"encoding/json"

	"otto/internal/chronotime"
	"otto/internal/serdejson"
)

// ProviderAccount mirrors otto_core::provider_accounts::ProviderAccount.
type ProviderAccount struct {
	ID        string          `json:"id"`
	Provider  string          `json:"provider"`
	Label     string          `json:"label"`
	CreatedAt chronotime.Time `json:"created_at"`
}
type CreateProviderAccount struct {
	Provider string `json:"provider"`
	Label    string `json:"label"`
}
type LoginProviderAccount struct {
	WorkspaceID string `json:"workspace_id"`
}

func textField(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Required: true}
}
func dateField(name string) serdejson.Field {
	f := textField(name)
	f.Validate = func(raw json.RawMessage) error { var t chronotime.Time; return json.Unmarshal(raw, &t) }
	return f
}
func ProviderAccountSchema() serdejson.Schema {
	return serdejson.Schema{Name: "ProviderAccount", Fields: []serdejson.Field{textField("id"), textField("provider"), textField("label"), dateField("created_at")}}
}
func CreateProviderAccountSchema() serdejson.Schema {
	return serdejson.Schema{Name: "CreateProviderAccount", Fields: []serdejson.Field{textField("provider"), textField("label")}}
}
func LoginProviderAccountSchema() serdejson.Schema {
	return serdejson.Schema{Name: "LoginProviderAccount", Fields: []serdejson.Field{textField("workspace_id")}}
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
func (a *ProviderAccount) UnmarshalJSON(data []byte) error {
	var v ProviderAccount
	if e := decodeModel(data, ProviderAccountSchema(), map[string]any{"id": &v.ID, "provider": &v.Provider, "label": &v.Label, "created_at": &v.CreatedAt}); e != nil {
		return e
	}
	*a = v
	return nil
}
func (a *CreateProviderAccount) UnmarshalJSON(data []byte) error {
	var v CreateProviderAccount
	if e := decodeModel(data, CreateProviderAccountSchema(), map[string]any{"provider": &v.Provider, "label": &v.Label}); e != nil {
		return e
	}
	*a = v
	return nil
}
func (a *LoginProviderAccount) UnmarshalJSON(data []byte) error {
	var v LoginProviderAccount
	if e := decodeModel(data, LoginProviderAccountSchema(), map[string]any{"workspace_id": &v.WorkspaceID}); e != nil {
		return e
	}
	*a = v
	return nil
}
