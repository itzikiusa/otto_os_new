package workflows

import (
	_ "embed"
	"encoding/json"
	"otto/internal/orderedjson"
)

// Literal assets captured from the exact copied source functions through the
// coordinator's pure Rust oracle. They are palette/templates, never execution
// responses. Provenance and full output live in testdata/pure-oracle-*.
//
//go:embed catalog.json
var catalogJSON []byte

//go:embed templates.json
var templatesJSON []byte

type NodeTypeSpec struct {
	Kind         string          `json:"kind"`
	Label        string          `json:"label"`
	Category     string          `json:"category"`
	Description  string          `json:"description"`
	Inputs       uint8           `json:"inputs"`
	Outputs      uint8           `json:"outputs"`
	Color        string          `json:"color"`
	Icon         string          `json:"icon"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
	ParamsSchema json.RawMessage `json:"params_schema,omitempty"`
}
type Template struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
	Icon         string `json:"icon"`
	Graph        Graph  `json:"graph"`
}

func Catalog() []NodeTypeSpec {
	var out []NodeTypeSpec
	if e := json.Unmarshal(catalogJSON, &out); e != nil {
		panic("invalid embedded workflow catalog: " + e.Error())
	}
	return out
}
func Templates() []Template {
	var out []Template
	if e := json.Unmarshal(templatesJSON, &out); e != nil {
		panic("invalid embedded workflow templates: " + e.Error())
	}
	return out
}
func KnownKind(kind string) bool {
	for _, n := range Catalog() {
		if n.Kind == kind {
			return true
		}
	}
	return false
}
func OutputSchema(kind string) json.RawMessage {
	for _, n := range Catalog() {
		if n.Kind == kind && len(n.OutputSchema) > 0 && string(n.OutputSchema) != "null" {
			return cloneRaw(n.OutputSchema)
		}
	}
	return nil
}

// A schema mismatch is an ordered warning, never proof of node failure or a
// replacement for a concrete node service's own verdict.
func ValidateNodeOutput(kind string, raw json.RawMessage) []string {
	warnings := []string{}
	schema := OutputSchema(kind)
	if schema == nil {
		return warnings
	}
	s, _ := orderedjson.Decode(schema)
	obj, ok := s.(*orderedjson.Object)
	if !ok {
		return warnings
	}
	value, _ := obj.Get("fields")
	fields, ok := value.(*orderedjson.Object)
	if !ok {
		return warnings
	}
	v, _ := orderedjson.Decode(raw)
	output, ok := v.(*orderedjson.Object)
	if !ok {
		return []string{kind + ": expected an object output"}
	}
	fields.Range(func(key string, typ any) bool {
		want, _ := typ.(string)
		got, exists := output.Get(key)
		if !exists {
			warnings = append(warnings, kind+": missing output field '"+key+"'")
			return true
		}
		if got == nil {
			return true
		}
		matches := true
		switch want {
		case "string":
			_, matches = got.(string)
		case "number":
			_, matches = got.(json.Number)
		case "boolean":
			_, matches = got.(bool)
		case "array":
			_, matches = got.([]any)
		case "object":
			_, matches = got.(*orderedjson.Object)
		}
		if !matches {
			warnings = append(warnings, kind+": output field '"+key+"' is not "+want)
		}
		return true
	})
	return warnings
}
