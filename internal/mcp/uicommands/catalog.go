// Package uicommands preserves the source agent UI catalog and its deliberately
// limited argument-schema validator. Native endpoint authorization remains
// independent of this catalog and of the document registration protocol.
package uicommands

import (
	"encoding/json"
	"fmt"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"slices"
	"strings"
)

const (
	ToolPrefix          = "ui_"
	Category            = "UI control"
	MinTimeoutMS uint64 = 1000
	MaxTimeoutMS uint64 = 120000
)

type Risk string

const (
	Read       Risk = "read"
	Navigate   Risk = "navigate"
	LocalWrite Risk = "local_write"
	Outward    Risk = "outward"
)

func (r Risk) Mutating() bool { return r == LocalWrite || r == Outward }
func (r Risk) label() string {
	switch r {
	case Read:
		return "read"
	case Navigate:
		return "navigate"
	case LocalWrite:
		return "local write — the user confirms each one"
	default:
		return "outward — the user confirms each one"
	}
}

var knownModules = []string{"shell", "home", "assistant", "agents", "history", "run-with-otto", "mission-control", "swarm", "loops", "workflows", "scheduled-tasks", "personal-agents", "git", "proof", "product", "vault", "design", "skills-eval", "connections", "aws", "kubernetes", "api", "browser", "mcp", "insights", "usage", "settings"}
var headless = []string{"presence", "db_list_connections", "db_mcp_query"}

type Spec struct {
	Name        string  `json:"name"`
	Module      string  `json:"module"`
	Route       string  `json:"route"`
	Risk        Risk    `json:"risk"`
	TimeoutMS   uint64  `json:"timeout_ms"`
	Headless    *string `json:"headless,omitempty"`
	Description string  `json:"description"`
	InputSchema any     `json:"input_schema"`
	Comment     *string `json:"$comment,omitempty"`
}

func (s Spec) Tool() string { return ToolPrefix + s.Name }
func clone(s Spec) Spec {
	s.InputSchema = orderedjson.Clone(s.InputSchema)
	if s.Headless != nil {
		v := *s.Headless
		s.Headless = &v
	}
	if s.Comment != nil {
		v := *s.Comment
		s.Comment = &v
	}
	return s
}

var commandSchema = serdejson.Schema{Name: "UiCommandSpec", DenyUnknown: true, Fields: []serdejson.Field{
	{Name: "name", Kind: serdejson.String, Required: true}, {Name: "module", Kind: serdejson.String, Required: true}, {Name: "route", Kind: serdejson.String, Required: true},
	{Name: "risk", Kind: serdejson.Enum, Variants: []string{"read", "navigate", "local_write", "outward"}, Required: true}, {Name: "timeout_ms", Kind: serdejson.Uint64, Required: true},
	{Name: "headless", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "description", Kind: serdejson.String, Required: true}, {Name: "input_schema", Kind: serdejson.Value, Required: true}, {Name: "$comment", Kind: serdejson.String, Nullable: true, Default: true},
}}
var catalogSchema = serdejson.Schema{Name: "CatalogFile", DenyUnknown: true, Fields: []serdejson.Field{{Name: "$comment", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "version", Kind: serdejson.Uint32, Required: true}, {Name: "commands", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &commandSchema}}}}

// Source embedded-file parsing accepts Serde's positional struct form as well
// as objects. Strict field validation precedes projecting generic schema Values.
func Parse(text string) (uint32, []Spec, error) {
	fields, err := parseFields([]byte(text), catalogSchema)
	if err != nil {
		return 0, nil, fmt.Errorf("ui-commands.json: %s", err)
	}
	var version uint32
	_ = json.Unmarshal(fields["version"], &version)
	var rows []json.RawMessage
	_ = json.Unmarshal(fields["commands"], &rows)
	out := make([]Spec, 0, len(rows))
	for _, row := range rows {
		f, e := parseFields(row, commandSchema)
		if e != nil {
			return 0, nil, fmt.Errorf("ui-commands.json: %s", e)
		}
		var s Spec
		_ = json.Unmarshal(f["name"], &s.Name)
		_ = json.Unmarshal(f["module"], &s.Module)
		_ = json.Unmarshal(f["route"], &s.Route)
		_ = json.Unmarshal(f["risk"], &s.Risk)
		_ = json.Unmarshal(f["timeout_ms"], &s.TimeoutMS)
		_ = json.Unmarshal(f["headless"], &s.Headless)
		_ = json.Unmarshal(f["description"], &s.Description)
		_ = json.Unmarshal(f["$comment"], &s.Comment)
		s.InputSchema, e = orderedjson.Decode(f["input_schema"])
		if e != nil {
			return 0, nil, e
		}
		out = append(out, s)
	}
	return version, out, nil
}
func parseFields(raw []byte, schema serdejson.Schema) (map[string]json.RawMessage, error) {
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return nil, fmt.Errorf("%s", e.Plain())
	}
	if err := serdejson.ProjectUnitEnums(fields, schema); err != nil {
		return nil, err
	}
	return fields, nil
}

var catalog = func() []Spec {
	_, v, e := Parse(sourceCatalog)
	if e != nil {
		return []Spec{}
	}
	return v
}()

func CatalogJSON() string { return sourceCatalog }
func Catalog() []Spec {
	out := make([]Spec, len(catalog))
	for i, s := range catalog {
		out[i] = clone(s)
	}
	return out
}
func Get(name string) *Spec {
	for _, s := range catalog {
		if s.Name == name {
			c := clone(s)
			return &c
		}
	}
	return nil
}
func ByTool(tool string) *Spec {
	if !strings.HasPrefix(tool, ToolPrefix) {
		return nil
	}
	return Get(strings.TrimPrefix(tool, ToolPrefix))
}
func IsUITool(tool string) bool { return ByTool(tool) != nil }
func ToolNames() []string {
	out := make([]string, len(catalog))
	for i, s := range catalog {
		out[i] = s.Tool()
	}
	return out
}
func Specs() []*orderedjson.Object {
	out := make([]*orderedjson.Object, 0, len(catalog))
	for _, s := range catalog {
		o := orderedjson.New()
		o.Set("name", "otto."+s.Tool())
		o.Set("mutating", s.Risk.Mutating())
		o.Set("category", Category)
		o.Set("description", fmt.Sprintf("%s [Agent UI control — runs visibly in the user's Otto window; needs the user's per-session \"Allow UI control\" grant. Risk: %s.]", s.Description, s.Risk.label()))
		o.Set("inputSchema", orderedjson.Clone(s.InputSchema))
		out = append(out, o)
	}
	return out
}
func PaneKey(route string) string {
	r := strings.TrimLeft(strings.TrimLeft(route, "#"), "/")
	// Split preserves empty segments (plugin//x is plugin/).
	parts := strings.Split(strings.ReplaceAll(r, "?", "/"), "/")
	m := parts[0]
	switch m {
	case "":
		return "agents"
	case "plugin":
		if len(parts) > 1 {
			return "plugin/" + parts[1]
		}
		return "plugin/"
	case "database", "brokers":
		return "connections"
	case "canvas":
		return "design"
	default:
		return m
	}
}
func CatalogProblems(version uint32, cmds []Spec) []string {
	out := []string{}
	if version != 1 {
		out = append(out, fmt.Sprintf("unsupported catalog version %d", version))
	}
	seen := map[string]bool{}
	for _, c := range cmds {
		n := c.Name
		add := func(s string) { out = append(out, n+": "+s) }
		if seen[n] {
			add("duplicate name")
		}
		seen[n] = true
		valid := n != "" && !strings.HasPrefix(n, "_") && !strings.HasSuffix(n, "_")
		for _, b := range []byte(n) {
			if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_') {
				valid = false
			}
		}
		if !valid {
			add("name must be snake_case [a-z0-9_]")
		}
		if !slices.Contains(knownModules, c.Module) {
			add("unknown module '" + c.Module + "'")
		}
		if c.Module == "shell" {
			if c.Route != "" {
				add("a shell command has no route")
			}
		} else if PaneKey(c.Route) != c.Module {
			add(fmt.Sprintf("route '%s' belongs to '%s', not module '%s'", c.Route, PaneKey(c.Route), c.Module))
		}
		if c.TimeoutMS < MinTimeoutMS || c.TimeoutMS > MaxTimeoutMS {
			add(fmt.Sprintf("timeout_ms %d outside %d..=%d", c.TimeoutMS, MinTimeoutMS, MaxTimeoutMS))
		}
		if c.Headless != nil {
			if c.Risk != Read {
				add("headless is only allowed on a read command")
			}
			if !slices.Contains(headless, *c.Headless) {
				add("unknown headless fallback '" + *c.Headless + "'")
			}
		}
		if len(strings.TrimSpace(c.Description)) < 20 {
			add("description too short")
		}
		schema := c.InputSchema
		ty, _ := get(schema, "type")
		if ty != "object" {
			add("input_schema.type must be \"object\"")
		}
		ap, _ := get(schema, "additionalProperties")
		if ap != false {
			add("input_schema.additionalProperties must be false")
		}
		props, _ := get(schema, "properties")
		if !isObject(props) {
			add("input_schema.properties must be an object")
		}
		if req, exists := get(schema, "required"); exists {
			if list, ok := req.([]any); ok {
				for _, r := range list {
					k, yes := r.(string)
					_, present := get(props, k)
					if !yes || !present {
						display := k
						if !yes {
							b, _ := orderedjson.Marshal(r)
							display = string(b)
						}
						add("required '" + display + "' is not a property")
					}
				}
			} else {
				add("input_schema.required must be an array")
			}
		}
		each(props, func(k string, v any) bool {
			ty, _ := get(v, "type")
			if _, ok := ty.(string); !ok {
				add("property '" + k + "' has no type")
			}
			return true
		})
	}
	return out
}
