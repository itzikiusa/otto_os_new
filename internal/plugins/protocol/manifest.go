// Package protocol defines Otto's language-independent subprocess plugin ABI.
package protocol

import (
	"encoding/json"
	"fmt"
	"otto/internal/serdejson"
)

// Manifest matches otto-plugin.json. A nil Health defaults to /health; an empty
// nonnil value is preserved for the supervisor's separate fallback behavior.
type Manifest struct {
	Slug        string   `json:"slug"`
	Name        string   `json:"name"`
	Icon        string   `json:"icon"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Exec        []string `json:"exec"`
	UI          *string  `json:"ui"`
	Health      *string  `json:"health"`
}

func ValidSlug(s string) bool {
	if len(s) == 0 || len(s) > 64 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
			return false
		}
	}
	return true
}

var manifestSchema = serdejson.Schema{Name: "PluginManifestFile", Fields: []serdejson.Field{
	{Name: "slug", Kind: serdejson.String, Required: true},
	{Name: "name", Kind: serdejson.String, Required: true},
	{Name: "icon", Kind: serdejson.String, Default: true},
	{Name: "version", Kind: serdejson.String, Default: true},
	{Name: "description", Kind: serdejson.String, Default: true},
	{Name: "exec", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "ui", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "health", Kind: serdejson.String, Nullable: true, Default: true},
}}

// ParseManifest enters the existing source Serde visitor on original bytes.
// Unknown fields retain IgnoredAny behavior; typed fields are visited in order.
func ParseManifest(data []byte) (Manifest, error) {
	fields, invalid := serdejson.Parse(data, manifestSchema)
	if invalid != nil {
		return Manifest{}, fmt.Errorf("parse otto-plugin.json: %s", invalid.Plain())
	}
	m := Manifest{Icon: "box"}
	for _, f := range []struct {
		name   string
		target any
	}{
		{"slug", &m.Slug}, {"name", &m.Name}, {"icon", &m.Icon}, {"version", &m.Version},
		{"description", &m.Description}, {"exec", &m.Exec}, {"ui", &m.UI}, {"health", &m.Health},
	} {
		if raw, ok := fields[f.name]; ok {
			if e := json.Unmarshal(raw, f.target); e != nil {
				return Manifest{}, e
			}
		}
	}
	if e := m.Validate(); e != nil {
		return Manifest{}, e
	}
	return m, nil
}

func (m Manifest) Validate() error {
	if !ValidSlug(m.Slug) {
		return fmt.Errorf("invalid slug '%s' (use ^[a-z][a-z0-9-]*$)", m.Slug)
	}
	if len(m.Exec) == 0 {
		return fmt.Errorf("manifest `exec` must not be empty")
	}
	return nil
}

func (m Manifest) HealthPath() string {
	if m.Health == nil {
		return "/health"
	}
	return *m.Health
}
