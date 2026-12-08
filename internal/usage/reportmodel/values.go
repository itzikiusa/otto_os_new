// Package reportmodel holds source usage report DTOs, pure rollups and SQL
// builders. It neither owns a store nor executes any SQL or process.
package reportmodel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"otto/internal/core"
	"otto/internal/serdejson"
)

func schemaPointer(s serdejson.Schema) *serdejson.Schema { return &s }

// ObjectEntry/OrderedObject carry the insertion order of production Serde
// Value maps (preserve_order is enabled by the daemon's otto-design dependency).
// Plain Go maps remain supported but cannot encode that production order.
type ObjectEntry struct {
	Key   string
	Value any
}
type OrderedObject []ObjectEntry

// NewOrderedObject mirrors Value's last-write-wins map insertion: updating an
// existing literal key retains its first insertion position. This differs from
// raw struct JSON duplicate checking, which belongs to DecodeJSON.
func NewOrderedObject(entries []ObjectEntry) OrderedObject {
	out := OrderedObject{}
	positions := map[string]int{}
	for _, entry := range entries {
		if i, exists := positions[entry.Key]; exists {
			out[i].Value = entry.Value
			continue
		}
		positions[entry.Key] = len(out)
		out = append(out, entry)
	}
	return out
}
func sourceEntries(value any) (OrderedObject, bool) {
	switch object := value.(type) {
	case OrderedObject:
		return NewOrderedObject(object), true
	case map[string]any:
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out := OrderedObject{}
		for _, key := range keys {
			out = append(out, ObjectEntry{key, object[key]})
		}
		return out, true
	}
	return nil, false
}

// Raw decoding validates source visitation first, then materializes only known
// fields. Unknown struct values retain IgnoredAny behavior, rather than being
// accidentally parsed as strict Value (including their numbers and Unicode).
func rawStruct(raw []byte, schema serdejson.Schema) (map[string]any, error) {
	selected, err := serdejson.Parse(raw, schema)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, field := range schema.Fields {
		if value, exists := selected[field.Name]; exists {
			parsed, err := rawTyped(value, field)
			if err != nil {
				return nil, err
			}
			out[field.Name] = parsed
		}
	}
	return out, nil
}
func rawTyped(raw []byte, field serdejson.Field) (any, error) {
	if field.Nullable && bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	switch field.Kind {
	case serdejson.Struct:
		return rawStruct(raw, *field.Schema)
	case serdejson.Array:
		var elements []json.RawMessage
		if err := json.Unmarshal(raw, &elements); err != nil {
			return nil, err
		}
		out := []any{}
		for _, element := range elements {
			v, err := rawTyped(element, *field.Element)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case serdejson.Enum:
		return serdejson.ParseEnum(raw, field.Variants)
	case serdejson.Float64:
		// This is the one raw-number materialization. FromValue below must
		// not run this parser again over an already materialized float.
		return serdejson.NormalizeNumber(string(bytes.TrimSpace(raw)))
	case serdejson.Uint8, serdejson.Uint32, serdejson.Uint64, serdejson.Usize:
		return json.Number(string(bytes.TrimSpace(raw))), nil
	default:
		var value any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(&value); err != nil {
			return nil, err
		}
		return value, nil
	}
}

func valueStruct(value any, schema serdejson.Schema) (map[string]any, error) {
	out := map[string]any{}
	if sequence, ok := value.([]any); ok {
		if len(sequence) > len(schema.Fields) {
			return nil, fmt.Errorf("invalid length %d, expected fewer elements in array", len(sequence))
		}
		for i, field := range schema.Fields {
			if i >= len(sequence) {
				if !field.Default {
					return nil, fmt.Errorf("invalid length %d, expected struct %s with %d elements", len(sequence), schema.Name, len(schema.Fields))
				}
				continue
			}
			v, err := valueTyped(sequence[i], field)
			if err != nil {
				return nil, err
			}
			out[field.Name] = v
		}
		return out, nil
	}
	entries, ok := sourceEntries(value)
	if !ok {
		return nil, valueTypeError(value, "struct "+schema.Name)
	}
	known := map[string]serdejson.Field{}
	for _, field := range schema.Fields {
		known[field.Name] = field
		for _, alias := range field.Aliases {
			known[alias] = field
		}
	}
	for _, entry := range entries {
		field, present := known[entry.Key]
		if !present {
			continue
		}
		if _, duplicate := out[field.Name]; duplicate {
			return nil, fmt.Errorf("duplicate field `%s`", field.Name)
		}
		parsed, err := valueTyped(entry.Value, field)
		if err != nil {
			return nil, err
		}
		out[field.Name] = parsed
	}
	for _, field := range schema.Fields {
		if _, present := out[field.Name]; field.Required && !present {
			return nil, fmt.Errorf("missing field `%s`", field.Name)
		}
	}
	return out, nil
}
func valueTyped(value any, field serdejson.Field) (any, error) {
	if field.Nullable && value == nil {
		return nil, nil
	}
	switch field.Kind {
	case serdejson.String:
		v, ok := value.(string)
		if !ok {
			return nil, valueTypeError(value, "a string")
		}
		return v, nil
	case serdejson.Bool:
		v, ok := value.(bool)
		if !ok {
			return nil, valueTypeError(value, "a boolean")
		}
		return v, nil
	case serdejson.Float64:
		return valueFloat(value)
	case serdejson.Uint8, serdejson.Uint32, serdejson.Uint64, serdejson.Usize:
		v, ok := valueUnsigned(value)
		bits, name := 64, "u64"
		if field.Kind == serdejson.Uint8 {
			bits, name = 8, "u8"
		}
		if field.Kind == serdejson.Uint32 {
			bits, name = 32, "u32"
		}
		if field.Kind == serdejson.Usize {
			name = "usize"
		}
		if ok && (bits == 64 || v < (uint64(1)<<uint(bits))) {
			if bits == 32 {
				return uint32(v), nil
			}
			return v, nil
		}
		reason := "invalid type"
		if ok || valueIsNegativeInteger(value) {
			reason = "invalid value"
		}
		return nil, fmt.Errorf("%s: %s, expected %s", reason, valueUnexpected(value), name)
	case serdejson.Struct:
		return valueStruct(value, *field.Schema)
	case serdejson.Array:
		values, ok := value.([]any)
		if !ok {
			return nil, valueTypeError(value, "a sequence")
		}
		out := []any{}
		for _, v := range values {
			parsed, err := valueTyped(v, *field.Element)
			if err != nil {
				return nil, err
			}
			out = append(out, parsed)
		}
		return out, nil
	case serdejson.Enum:
		if entries, ok := value.(OrderedObject); ok {
			object := map[string]any{}
			for _, entry := range NewOrderedObject(entries) {
				object[entry.Key] = entry.Value
			}
			value = object
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		name, err := serdejson.ParseEnum(raw, field.Variants)
		var typed *serdejson.Error
		if errors.As(err, &typed) {
			return nil, errors.New(typed.Message)
		}
		return name, err
	}
	return nil, fmt.Errorf("unsupported source field kind %d", field.Kind)
}
func valueUnsigned(value any) (uint64, bool) {
	switch v := value.(type) {
	case uint64:
		return v, true
	case uint32:
		return uint64(v), true
	case int:
		if v >= 0 {
			return uint64(v), true
		}
	case int64:
		if v >= 0 {
			return uint64(v), true
		}
	case json.Number:
		n, err := strconv.ParseUint(string(v), 10, 64)
		return n, err == nil
	}
	return 0, false
}
func valueIsNegativeInteger(value any) bool {
	switch v := value.(type) {
	case int:
		return v < 0
	case int64:
		return v < 0
	case json.Number:
		_, err := strconv.ParseInt(string(v), 10, 64)
		return err == nil && strings.HasPrefix(string(v), "-") && v != "-0"
	}
	return false
}
func valueFloat(value any) (float64, error) {
	var v float64
	switch n := value.(type) {
	case float64:
		v = n
	case float32:
		v = float64(n)
	case uint64:
		v = float64(n)
	case uint32:
		v = float64(n)
	case int:
		v = float64(n)
	case int64:
		v = float64(n)
	case json.Number:
		var err error
		v, err = strconv.ParseFloat(string(n), 64)
		if err != nil {
			return 0, valueTypeError(value, "f64")
		}
	default:
		return 0, valueTypeError(value, "f64")
	}
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return 0, fmt.Errorf("nonfinite number cannot be represented by serde_json::Value")
	}
	return v, nil
}
func valueUnexpected(value any) string {
	if value == nil {
		return "null"
	}
	switch v := value.(type) {
	case string:
		raw, _ := json.Marshal(v)
		return "string " + string(raw)
	case bool:
		return fmt.Sprintf("boolean `%t`", v)
	case []any:
		return "sequence"
	case map[string]any:
		return "map"
	case OrderedObject:
		return "map"
	case float64:
		return "floating point `" + string(serdejson.MarshalFloat64(v)) + "`"
	case json.Number:
		if n, ok := valueUnsigned(v); ok {
			return fmt.Sprintf("integer `%d`", n)
		}
		if n, err := strconv.ParseInt(string(v), 10, 64); err == nil && v != "-0" {
			return fmt.Sprintf("integer `%d`", n)
		}
		if f, err := strconv.ParseFloat(string(v), 64); err == nil {
			return "floating point `" + string(serdejson.MarshalFloat64(f)) + "`"
		}
	default:
		if n, ok := valueUnsigned(v); ok {
			return fmt.Sprintf("integer `%d`", n)
		}
		if n, ok := v.(int64); ok {
			return fmt.Sprintf("integer `%d`", n)
		}
		if n, ok := v.(int); ok {
			return fmt.Sprintf("integer `%d`", n)
		}
	}
	return fmt.Sprintf("unsupported Go value %T", value)
}
func valueTypeError(value any, expected string) error {
	return fmt.Errorf("invalid type: %s, expected %s", valueUnexpected(value), expected)
}
func unsupportedDestination(value any) error {
	return fmt.Errorf("unsupported usage row destination %T", value)
}

// DecodeValue is the source from_value path for the concrete report DTOs. Its
// numbers have already been materialized by the transport or caller. It never
// marshals them back into raw JSON and reparses source arithmetic a second time.
func DecodeValue[T any](value any) (T, error) { return decodeKnown[T](value) }

// DecodeJSON enters source visitation before Go's standard Unmarshal syntax
// precheck. Use this path for raw HTTP or persisted DTO bytes when an early
// typed/duplicate error must precede a later malformed value. It also validates
// the aliased common DTOs with this leaf's exact typed f64 schemas.
func DecodeJSON[T any](raw []byte) (T, error) { return decodeRawKnown[T](raw) }
func DecodeRows[T any](raw []any) ([]T, error) {
	out := []T{}
	for _, value := range raw {
		row, err := DecodeValue[T](value)
		if err != nil {
			return nil, core.Error{Kind: core.Internal, Detail: "decode usage row: " + err.Error()}
		}
		out = append(out, row)
	}
	return out, nil
}
func JSONU64(value any) (uint64, bool) {
	if v, ok := valueUnsigned(value); ok {
		return v, true
	}
	if text, ok := value.(string); ok {
		if strings.HasPrefix(text, "+") {
			text = text[1:]
		}
		v, err := strconv.ParseUint(text, 10, 64)
		return v, err == nil
	}
	return 0, false
}
