// Package profiles preserves source MCP tool-list narrowing. A profile never
// grants token scope, RBAC, enable-list, approval or resource permissions.
package profiles

import (
	"fmt"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"slices"
	"strings"
)

const MaxProfilesPerSession = 16

type ToolGroup struct {
	ID, Label, Description string
	Prefixes, Exact        []string
}

func (g ToolGroup) Contains(key string) bool {
	if slices.Contains(g.Exact, key) {
		return true
	}
	for _, prefix := range g.Prefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}
func cloneGroup(g ToolGroup) ToolGroup {
	g.Prefixes = slices.Clone(g.Prefixes)
	g.Exact = slices.Clone(g.Exact)
	return g
}
func Groups() []ToolGroup {
	out := make([]ToolGroup, len(sourceGroups))
	for i, g := range sourceGroups {
		out[i] = cloneGroup(g)
	}
	return out
}
func Group(id string) *ToolGroup {
	for _, g := range sourceGroups {
		if g.ID == id {
			copy := cloneGroup(g)
			return &copy
		}
	}
	return nil
}
func Canonical(name string) string {
	return strings.TrimPrefix(strings.TrimPrefix(name, "otto."), "otto_")
}
func GroupOf(name string) *ToolGroup {
	key := Canonical(name)
	for _, g := range sourceGroups {
		if g.Contains(key) {
			copy := cloneGroup(g)
			return &copy
		}
	}
	return nil
}

type Preset struct {
	ID, Name string
	AllTools bool
	Groups   []string
}

func Presets() []Preset {
	out := slices.Clone(sourcePresets)
	for i := range out {
		out[i].Groups = slices.Clone(out[i].Groups)
	}
	return out
}

type Definition struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	AllTools     bool     `json:"all_tools"`
	Groups       []string `json:"groups"`
	IncludeTools []string `json:"include_tools"`
	ExcludeTools []string `json:"exclude_tools"`
}

func (d Definition) Allows(tool string) bool {
	key := Canonical(tool)
	has := func(list []string) bool {
		for _, name := range list {
			if Canonical(name) == key {
				return true
			}
		}
		return false
	}
	if has(d.ExcludeTools) {
		return false
	}
	if d.AllTools || has(d.IncludeTools) {
		return true
	}
	group := GroupOf(key)
	return group != nil && slices.Contains(d.Groups, group.ID)
}
func (d Definition) IsFull() bool { return d.AllTools && len(d.ExcludeTools) == 0 }

type Filter struct {
	IDs      []string     `json:"ids"`
	Label    string       `json:"label"`
	Profiles []Definition `json:"profiles"`
}

func NewFilter(profiles []Definition) Filter {
	f := Filter{IDs: []string{}, Profiles: profiles}
	names := []string{}
	for _, p := range profiles {
		f.IDs = append(f.IDs, p.ID)
		names = append(names, p.Name)
	}
	f.Label = strings.Join(names, " + ")
	return f
}
func (f Filter) IsUnrestricted() bool {
	if len(f.Profiles) == 0 {
		return true
	}
	for _, p := range f.Profiles {
		if p.IsFull() {
			return true
		}
	}
	return false
}
func (f Filter) Allows(tool string) bool {
	if f.IsUnrestricted() {
		return true
	}
	for _, p := range f.Profiles {
		if p.Allows(tool) {
			return true
		}
	}
	return false
}
func (f Filter) Denial(tool string) string {
	return fmt.Sprintf("tool '%s' is not in the MCP profile \"%s\" this connection runs under — profiles narrow the Otto tool list. Pick a profile that includes it (Otto → session ⋯ → MCP tools, then restart the agent; or attach a connection with another profile).", tool, f.Label)
}
func (f Filter) RetainListed(tools []any) []any {
	if f.IsUnrestricted() {
		return tools
	}
	out := []any{}
	for _, tool := range tools {
		var value any
		switch object := tool.(type) {
		case map[string]any:
			value = object["name"]
		case *orderedjson.Object:
			if object != nil {
				value, _ = object.Get("name")
			}
		}
		name, ok := value.(string)
		if ok && f.Allows(name) {
			out = append(out, tool)
		}
	}
	return out
}
func ParseIDs(raw string) []string {
	out := []string{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
			if len(out) == MaxProfilesPerSession {
				break
			}
		}
	}
	return out
}
func NormalizeFields(groups, include, exclude []string) ([]string, []string, []string, error) {
	gs := []string{}
	for _, g := range groups {
		g = strings.TrimSpace(g)
		if Group(g) == nil {
			return nil, nil, nil, core.Error{Kind: core.Invalid, Detail: "unknown tool group '" + g + "'"}
		}
		if !slices.Contains(gs, g) {
			gs = append(gs, g)
		}
	}
	tools := func(list []string) ([]string, error) {
		out := []string{}
		for _, name := range list {
			key := Canonical(strings.TrimSpace(name))
			if key == "" || GroupOf(key) == nil {
				return nil, core.Error{Kind: core.Invalid, Detail: "unknown Otto tool '" + strings.TrimSpace(name) + "'"}
			}
			if !slices.Contains(out, key) {
				out = append(out, key)
			}
		}
		return out, nil
	}
	inc, err := tools(include)
	if err != nil {
		return nil, nil, nil, err
	}
	exc, err := tools(exclude)
	if err != nil {
		return nil, nil, nil, err
	}
	return gs, inc, exc, nil
}
