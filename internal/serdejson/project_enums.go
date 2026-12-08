package serdejson

import (
	"bytes"
	"encoding/json"
)

// ProjectUnitEnums converts only present, non-null direct Enum fields after
// their owning schema has validated the input. It adds no defaults, walks no
// opaque Values or unknown members, and leaves nested DTOs to their owners.
func ProjectUnitEnums(fields map[string]json.RawMessage, schema Schema) error {
	for _, field := range schema.Fields {
		if field.Kind != Enum {
			continue
		}
		raw, present := fields[field.Name]
		if !present || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			continue
		}
		name, err := ParseEnum(raw, field.Variants)
		if err != nil {
			return err
		}
		encoded, err := json.Marshal(name)
		if err != nil {
			return err
		}
		fields[field.Name] = encoded
	}
	return nil
}
