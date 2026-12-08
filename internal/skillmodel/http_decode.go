package skillmodel

import (
	"otto/internal/serdejson"
	"reflect"
)

// SchemaFor exposes the same source-derived typed visitor to HTTP extraction.
// T is a concrete Skills DTO; it does not infer a schema from untrusted input.
func SchemaFor[T any]() serdejson.Schema {
	t := reflect.TypeFor[T]()
	return schemaFor(t, t.Name())
}

// DecodeJSON enters the typed source visitor before any generic JSON precheck,
// preserving early field diagnostics even when later input is malformed.
func DecodeJSON[T any](raw []byte) (T, error) {
	var value T
	e := decodeDTO(raw, &value, reflect.TypeFor[T]().Name())
	return value, e
}
