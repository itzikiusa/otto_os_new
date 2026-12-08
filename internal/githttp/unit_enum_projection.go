package githttp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
)

// The owning streaming schema has already validated the complete body. Project
// only its declared unit enums before Go's string DTO unmarshalling. Nested
// traversal is restricted to known Struct/Array shapes containing enum fields;
// Values, unknown fields and user strings never become enum input.
func projectGitUnitEnums(fields map[string]json.RawMessage, schema httpjson.Schema) error {
	if err := serdejson.ProjectUnitEnums(fields, schema); err != nil {
		return err
	}
	for _, field := range schema.Fields {
		if field.Kind == httpjson.Enum || !gitFieldContainsEnum(field) {
			continue
		}
		raw, ok := fields[field.Name]
		if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			continue
		}
		projected, err := projectGitNestedEnums(raw, field)
		if err != nil {
			return err
		}
		fields[field.Name] = projected
	}
	return nil
}
func gitFieldContainsEnum(field httpjson.Field) bool {
	switch field.Kind {
	case httpjson.Enum:
		return true
	case httpjson.Struct:
		if field.Schema != nil {
			for _, child := range field.Schema.Fields {
				if gitFieldContainsEnum(child) {
					return true
				}
			}
		}
	case httpjson.Array:
		if field.Element != nil {
			return gitFieldContainsEnum(*field.Element)
		}
	}
	return false
}
func projectGitNestedEnums(raw json.RawMessage, field httpjson.Field) (json.RawMessage, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return raw, nil
	}
	switch field.Kind {
	case httpjson.Enum:
		// Element fields have no JSON member name; give the already validated unit
		// a local projection slot rather than teaching the shared helper recursion.
		field.Name = "unit"
		fields := map[string]json.RawMessage{"unit": raw}
		err := serdejson.ProjectUnitEnums(fields, httpjson.Schema{Fields: []httpjson.Field{field}})
		return fields["unit"], err
	case httpjson.Struct:
		if field.Schema == nil {
			return raw, nil
		}
		// Parse the known DTO schema, including its source sequence representation.
		// Unknown members use IgnoredAny; this is never a strict Value decode.
		fields, parseErr := serdejson.Parse(raw, *field.Schema)
		if parseErr != nil {
			return nil, parseErr
		}
		if err := projectGitUnitEnums(fields, *field.Schema); err != nil {
			return nil, err
		}
		return json.Marshal(fields)
	case httpjson.Array:
		if field.Element == nil || !gitFieldContainsEnum(*field.Element) {
			return raw, nil
		}
		var elements []json.RawMessage
		if err := json.Unmarshal(raw, &elements); err != nil {
			return nil, err
		}
		for i, value := range elements {
			projected, err := projectGitNestedEnums(value, *field.Element)
			if err != nil {
				return nil, err
			}
			elements[i] = projected
		}
		return json.Marshal(elements)
	}
	return raw, nil
}
func decodeGitFields[T any](w http.ResponseWriter, fields map[string]json.RawMessage, schema httpjson.Schema) (T, bool) {
	var value T
	err := projectGitUnitEnums(fields, schema)
	if err == nil {
		var raw []byte
		raw, err = json.Marshal(fields)
		if err == nil {
			err = json.Unmarshal(raw, &value)
		}
	}
	if err != nil {
		httpjson.Text(w, 422, "Failed to deserialize the JSON body: "+err.Error())
		return value, false
	}
	return value, true
}
