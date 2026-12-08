package memory

import (
	"encoding/json"
	"fmt"
	"otto/internal/serdejson"
	"reflect"
)

func requestSchemaType(t reflect.Type) serdejson.Schema {
	s := remoteSchema(t)
	for i := range s.Fields {
		f := &s.Fields[i]
		switch t {
		case reflect.TypeOf(NewMemory{}):
			switch f.Name {
			case "scope", "kind", "title", "body", "source_kind":
			default:
				f.Default = true
				f.Required = false
			}
		case reflect.TypeOf(MemoryQuery{}), reflect.TypeOf(MemoryPatch{}), reflect.TypeOf(GraphifyGraph{}):
			f.Default = true
			f.Required = false
		case reflect.TypeOf(GraphifyNode{}):
			if f.Name != "id" {
				f.Default = true
				f.Required = false
			}
		case reflect.TypeOf(GraphifyEdge{}):
			if f.Name != "source" && f.Name != "target" {
				f.Default = true
				f.Required = false
			}
		}
		if t == reflect.TypeOf(MemoryQuery{}) && f.Name == "mode" {
			f.Kind = serdejson.Enum
			f.Variants = []string{"hybrid", "semantic", "keyword"}
		}
		if f.Kind == serdejson.Struct {
			ss := requestSchemaType(fieldType(t, f.Name))
			f.Schema = &ss
		}
		if f.Kind == serdejson.Array && f.Element.Kind == serdejson.Struct {
			ss := requestSchemaType(fieldType(t, f.Name).Elem())
			f.Element.Schema = &ss
		}
	}
	return s
}
func fieldType(t reflect.Type, name string) reflect.Type {
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if sf.Tag.Get("json") == name {
			ft := sf.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			return ft
		}
	}
	panic("missing request field " + name)
}
func NewMemoryRequestSchema() serdejson.Schema { return requestSchemaType(reflect.TypeOf(NewMemory{})) }
func MemoryPatchRequestSchema() serdejson.Schema {
	return requestSchemaType(reflect.TypeOf(MemoryPatch{}))
}
func MemoryQueryRequestSchema() serdejson.Schema {
	return requestSchemaType(reflect.TypeOf(MemoryQuery{}))
}
func GraphifyRequestSchema() serdejson.Schema {
	return requestSchemaType(reflect.TypeOf(GraphifyGraph{}))
}

// DecodeRequest materializes only the source Memory request DTOs, after applying
// the same shared typed Serde validation used by the HTTP extraction adapter.
func DecodeRequest(raw []byte, out any) error {
	switch p := out.(type) {
	case *NewMemory:
		*p = DefaultNewMemory()
	case *MemoryQuery:
		*p = MemoryQuery{Kinds: []string{}, Tags: []string{}, Entities: []string{}, Mode: Hybrid}
	case *MemoryPatch:
		*p = MemoryPatch{}
	case *GraphifyGraph:
		*p = GraphifyGraph{Nodes: []GraphifyNode{}, Edges: []GraphifyEdge{}}
	default:
		return fmt.Errorf("unsupported memory request destination")
	}
	v := reflect.ValueOf(out).Elem()
	s := requestSchemaType(v.Type())
	if _, e := serdejson.Parse(raw, s); e != nil {
		return e
	}
	return assignMemoryValue(raw, v, requestSchemaType)
}
func DecodeRequestFields(fields map[string]json.RawMessage, out any) error {
	raw, e := json.Marshal(fields)
	if e != nil {
		return e
	}
	return DecodeRequest(raw, out)
}
