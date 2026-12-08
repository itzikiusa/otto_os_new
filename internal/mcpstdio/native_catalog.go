package mcpstdio

import (
	_ "embed"
	"errors"
	"strings"
	"sync"

	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
)

//go:embed catalog_literals.json
var nativeLiteralBytes []byte

// All consumers below only read these private cloned source specs.
var nativeGovernedSpecs = sync.OnceValue(outward.ToolSpecs)

var nativeCatalogOnce = sync.OnceValues(func() ([]any, error) {
	value, err := orderedjson.Decode(nativeLiteralBytes)
	if err != nil {
		return nil, err
	}
	root, ok := value.(*orderedjson.Object)
	if !ok {
		return nil, errors.New("invalid native literal fixture")
	}
	base, ok := serverValue(root, "base").([]any)
	if !ok {
		return nil, errors.New("missing native base literal")
	}
	console, ok := serverValue(root, "console").([]any)
	if !ok {
		return nil, errors.New("missing console literal")
	}
	assistant, ok := serverValue(root, "assistant").([]any)
	if !ok {
		return nil, errors.New("missing assistant literal")
	}
	twins, ok := serverValue(root, "twins").([]any)
	if !ok {
		return nil, errors.New("missing native twin source metadata")
	}
	tools := append(append([]any{}, base...), console...)
	specs := nativeGovernedSpecs()
	for _, twin := range twins {
		short := serverString(twin, "short")
		var source map[string]any
		for _, spec := range specs {
			if spec["name"] == "otto."+short {
				source = spec
				break
			}
		}
		if source == nil {
			continue
		}
		props := orderedjson.New()
		if scoped, ok := serverValue(twin, "scoped").([]any); ok {
			for _, entry := range scoped {
				pair, ok := entry.([]any)
				if !ok || len(pair) != 2 {
					return nil, errors.New("invalid native scoped source literal")
				}
				key, ok := pair[0].(string)
				if !ok {
					return nil, errors.New("invalid native scoped field")
				}
				prop := serverObject(orderedjson.Entry{Key: "type", Value: "string"})
				if desc, ok := pair[1].(string); ok {
					prop.Set("description", desc)
				}
				props.Set(key, prop)
			}
		}
		description, _ := source["description"].(string)
		description = strings.ReplaceAll(description, "otto.", "otto_")
		if note, ok := serverValue(twin, "note").(string); ok {
			description += " " + note
		}
		tools = append(tools, serverObject(orderedjson.Entry{Key: "name", Value: "otto_" + short}, orderedjson.Entry{Key: "description", Value: description}, orderedjson.Entry{Key: "inputSchema", Value: nativeTwinSchema(source["inputSchema"], serverObject(orderedjson.Entry{Key: "properties", Value: props}))}))
	}
	tools = append(tools, assistant...)
	return tools, nil
})

func nativeCatalog() ([]any, error) {
	tools, err := nativeCatalogOnce()
	if err != nil {
		return nil, err
	}
	return orderedjson.Clone(tools).([]any), nil
}
func nativeTwinSchema(catalog, native any) any {
	var rewrite func(any) any
	rewrite = func(value any) any {
		switch v := value.(type) {
		case *orderedjson.Object:
			out := orderedjson.New()
			v.Range(func(key string, value any) bool {
				if text, ok := value.(string); ok && key == "description" {
					out.Set(key, strings.ReplaceAll(text, "otto.", "otto_"))
				} else {
					out.Set(key, rewrite(value))
				}
				return true
			})
			return out
		case []any:
			out := make([]any, len(v))
			for i, value := range v {
				out[i] = rewrite(value)
			}
			return out
		default:
			return v
		}
	}
	out, ok := rewrite(catalog).(*orderedjson.Object)
	if !ok {
		return rewrite(catalog)
	}
	if props, ok := serverValue(out, "properties").(*orderedjson.Object); ok {
		for _, scoped := range []string{"workspace_id", "session_id"} {
			if own, present := serverField(serverValue(native, "properties"), scoped); present {
				props.Set(scoped, orderedjson.Clone(own))
			} else {
				props = objectSwapRemove(props, scoped)
			}
		}
		out.Set("properties", props)
	}
	if required, ok := serverValue(out, "required").([]any); ok {
		kept := []any{}
		for _, entry := range required {
			key, _ := entry.(string)
			if key != "workspace_id" && key != "session_id" {
				kept = append(kept, entry)
			}
		}
		if len(kept) == 0 {
			out = objectSwapRemove(out, "required")
		} else {
			out.Set("required", kept)
		}
	}
	return out
}

// serde_json::Map::remove with preserve_order uses IndexMap swap_remove, so
// a removed field is replaced by the last entry rather than shifting siblings.
func objectSwapRemove(object *orderedjson.Object, key string) *orderedjson.Object {
	entries := []orderedjson.Entry{}
	index := -1
	object.Range(func(k string, value any) bool {
		if k == key {
			index = len(entries)
		}
		entries = append(entries, orderedjson.Entry{Key: k, Value: value})
		return true
	})
	if index < 0 {
		return object
	}
	entries[index] = entries[len(entries)-1]
	entries = entries[:len(entries)-1]
	return serverObject(entries...)
}
