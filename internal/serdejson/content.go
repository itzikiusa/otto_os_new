package serdejson

import "encoding/json"

// contentValue preserves scalar kinds when adapting an already materialized
// Value. Standard encoding/json would turn an integral f64 into an integer.
// Ordered Value implementations supply their existing source serializer.
func contentValue(value any) (any, error) {
	switch v := value.(type) {
	case json.Marshaler:
		raw, e := v.MarshalJSON()
		return json.RawMessage(raw), e
	case float64:
		return json.RawMessage(MarshalFloat64(v)), nil
	case float32:
		return json.RawMessage(MarshalFloat64(float64(v))), nil
	case json.Number:
		return NormalizeNumber(string(v))
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			normalized, e := contentValue(item)
			if e != nil {
				return nil, e
			}
			out[key] = normalized
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			normalized, e := contentValue(item)
			if e != nil {
				return nil, e
			}
			out[i] = normalized
		}
		return out, nil
	default:
		return value, nil
	}
}

// ParseContentValue visits an already constructed source JSON Value. Capture
// validation and duplicate collapse belong to the caller's original Value
// decoder. This boundary deliberately does not impose a second JSON depth gate.
// Ordered objects may implement json.Marshaler with the shared source scalar
// serializer; standard maps/arrays retain f64 and wide unsigned number kinds.
func ParseContentValue(value any, schema Schema) (map[string]json.RawMessage, *Error) {
	normalized, e := contentValue(value)
	if e != nil {
		return nil, &Error{Category: Data, Message: e.Error()}
	}
	raw, e := json.Marshal(normalized)
	if e != nil {
		return nil, &Error{Category: Data, Message: e.Error()}
	}
	p := parser{b: raw, content: true}
	fields, failure := p.structure(schema, "")
	if failure != nil {
		return nil, &Error{Category: Data, Message: failure.Message}
	}
	return fields, nil
}

// ParseContent deserializes a buffered Serde Content payload. Capture traverses
// the whole strict JSON value before typed dispatch; payload data errors have
// neither a source coordinate nor an internal field path. A containing typed
// deserializer may attach its own path to the returned error.
// Schema.Name is the name following "struct", e.g. "variant Action::Broadcast".
func ParseContent(raw []byte, schema Schema) (map[string]json.RawMessage, *Error) {
	capture := parser{b: raw}
	if e := capture.any("", false); e != nil {
		return nil, e
	}
	if capture.peek() != 0 || capture.i != len(raw) {
		return nil, capture.err(400, "", "trailing characters", capture.i+1)
	}
	p := parser{b: raw, content: true}
	values, e := p.structure(schema, "")
	if e != nil {
		return nil, &Error{Category: Data, Message: e.Message}
	}
	return values, nil
}
