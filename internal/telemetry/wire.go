package telemetry

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/serdejson"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// The shared typed visitor preserves source failure order and numeric kinds.
// Deny-unknown structs reject at the key, before attempting a malformed value.
func decodeFields(raw []byte, schema serdejson.Schema, denyUnknown bool) (map[string]json.RawMessage, error) {
	if denyUnknown && bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		known := map[string]serdejson.Field{}
		names := []string{}
		for _, f := range schema.Fields {
			known[f.Name] = f
			names = append(names, "`"+f.Name+"`")
		}
		seen := map[string]bool{}
		_, e := serdejson.VisitMapPrefix(raw, func(key string) (serdejson.Field, *serdejson.Error) {
			f, ok := known[key]
			if !ok {
				return serdejson.Field{}, &serdejson.Error{Category: serdejson.Data, Message: fmt.Sprintf("unknown field `%s`, expected one of %s", key, strings.Join(names, ", "))}
			}
			if seen[key] {
				return serdejson.Field{}, &serdejson.Error{Category: serdejson.Data, Message: "duplicate field `" + key + "`"}
			}
			seen[key] = true
			return f, nil
		})
		if e != nil {
			return nil, errors.New(e.Plain())
		}
	}
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return nil, errors.New(e.Plain())
	}
	for _, f := range schema.Fields {
		if f.Kind != serdejson.Float64 {
			continue
		}
		v, ok := fields[f.Name]
		if !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			continue
		}
		n, e := serdejson.NormalizeNumber(string(v))
		if e != nil {
			return nil, e
		}
		fields[f.Name] = json.RawMessage(n.String())
	}
	return fields, nil
}
func decodeSelected(fields map[string]json.RawMessage, out any) error {
	raw, e := json.Marshal(fields)
	if e != nil {
		return e
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	return decoder.Decode(out)
}
func normalizeValues(v any) {
	switch values := v.(type) {
	case map[string]any:
		for k, v := range values {
			if n, ok := v.(json.Number); ok {
				normalized, e := serdejson.NormalizeNumber(n.String())
				if e == nil {
					values[k] = normalized
				}
			} else {
				normalizeValues(v)
			}
		}
	case []any:
		for i, v := range values {
			if n, ok := v.(json.Number); ok {
				normalized, e := serdejson.NormalizeNumber(n.String())
				if e == nil {
					values[i] = normalized
				}
			} else {
				normalizeValues(v)
			}
		}
	}
}

const nanoMessage = "nanoseconds must be a nonnegative integer or decimal string"

func validateNano(raw json.RawMessage) error { _, e := decodeNano(raw); return e }
func decodeNano(raw []byte) (uint64, error) {
	if _, e := serdejson.ParseValue(raw); e != nil {
		return 0, e
	}
	var v any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if e := decoder.Decode(&v); e != nil {
		return 0, e
	}
	var digits string
	switch value := v.(type) {
	case string:
		digits = value
		if strings.HasPrefix(digits, "+") {
			digits = digits[1:]
		}
	case json.Number:
		n, e := serdejson.NormalizeNumber(value.String())
		if e != nil {
			return 0, e
		}
		digits = n.String()
		if strings.ContainsAny(digits, "-.eE") {
			return 0, errors.New(nanoMessage)
		}
	default:
		return 0, errors.New(nanoMessage)
	}
	if digits == "" {
		return 0, errors.New(nanoMessage)
	}
	for _, c := range []byte(digits) {
		if c < '0' || c > '9' {
			return 0, errors.New(nanoMessage)
		}
	}
	value, e := strconv.ParseUint(digits, 10, 64)
	if e != nil {
		return 0, errors.New(nanoMessage)
	}
	return value, nil
}
func formatU64(v uint64) string { return strconv.FormatUint(v, 10) }

// Source structs use f64 JSON formatting (including null for nonfinite values),
// Vec/BTreeMap empty containers and ordered struct fields. Keep that wire shape
// without changing the public fields from ordinary typed Go numbers.
func marshalSource(v any) ([]byte, error) {
	var out bytes.Buffer
	if e := writeSource(&out, reflect.ValueOf(v)); e != nil {
		return nil, e
	}
	return out.Bytes(), nil
}
func writeSource(out *bytes.Buffer, v reflect.Value) error {
	if !v.IsValid() {
		out.WriteString("null")
		return nil
	}
	if v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer {
		if v.IsNil() {
			out.WriteString("null")
			return nil
		}
		return writeSource(out, v.Elem())
	}
	if v.CanInterface() {
		switch n := v.Interface().(type) {
		case json.Number:
			normalized, e := serdejson.NormalizeNumber(n.String())
			if e != nil {
				return e
			}
			out.WriteString(normalized.String())
			return nil
		case json.RawMessage:
			if _, e := serdejson.ParseValue(n); e != nil {
				return e
			}
			out.Write(n)
			return nil
		}
	}
	switch v.Kind() {
	case reflect.Bool:
		out.WriteString(strconv.FormatBool(v.Bool()))
	case reflect.String:
		b, _ := json.Marshal(v.String())
		out.Write(b)
	case reflect.Float32, reflect.Float64:
		out.Write(serdejson.MarshalFloat64(v.Float()))
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		out.WriteString(strconv.FormatInt(v.Int(), 10))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		out.WriteString(strconv.FormatUint(v.Uint(), 10))
	case reflect.Slice, reflect.Array:
		out.WriteByte('[')
		for i := 0; i < v.Len(); i++ {
			if i > 0 {
				out.WriteByte(',')
			}
			if e := writeSource(out, v.Index(i)); e != nil {
				return e
			}
		}
		out.WriteByte(']')
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return fmt.Errorf("telemetry: unsupported map key")
		}
		keys := v.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
		out.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			key, _ := json.Marshal(k.String())
			out.Write(key)
			out.WriteByte(':')
			if e := writeSource(out, v.MapIndex(k)); e != nil {
				return e
			}
		}
		out.WriteByte('}')
	case reflect.Struct:
		out.WriteByte('{')
		fields := v.Type()
		for i := 0; i < v.NumField(); i++ {
			if i > 0 {
				out.WriteByte(',')
			}
			name := fields.Field(i).Tag.Get("json")
			if name == "" {
				name = fields.Field(i).Name
			}
			key, _ := json.Marshal(name)
			out.Write(key)
			out.WriteByte(':')
			if e := writeSource(out, v.Field(i)); e != nil {
				return e
			}
		}
		out.WriteByte('}')
	default:
		return fmt.Errorf("telemetry: unsupported JSON value %s", v.Kind())
	}
	return nil
}
