package vaultdocs

import (
	"bytes"
	"encoding/json"
	"errors"
	"otto/internal/serdejson"
)

// sourceDecode lets the source visitor own validation and error positions. Go
// sees only recognized, recursively materialized fields: its case-insensitive
// struct matching and lack of positional structs cannot change source values.
func sourceDecode(raw []byte, schema serdejson.Schema, out any) error {
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return e
	}
	canonical, e2 := sourceFieldsJSON(fields, schema)
	if e2 != nil {
		return e2
	}
	return json.Unmarshal(canonical, out)
}

// sourceFieldsJSON materializes the exact fields returned by a successful
// source schema parse. HTTP adapters use this before re-encoding their parsed
// fields, so ignored nested values never pass through Go's JSON depth checker.
func sourceFieldsJSON(fields map[string]json.RawMessage, schema serdejson.Schema) ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	first := true
	for _, field := range schema.Fields {
		raw, ok := fields[field.Name]
		if !ok {
			continue
		}
		value, e := sourceFieldJSON(raw, field)
		if e != nil {
			return nil, e
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		key, _ := json.Marshal(field.Name)
		out.Write(key)
		out.WriteByte(':')
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}
func sourceFieldJSON(raw []byte, field serdejson.Field) ([]byte, error) {
	raw = bytes.TrimSpace(raw)
	if bytes.Equal(raw, []byte("null")) {
		return raw, nil
	}
	if field.Kind == serdejson.Struct && field.Schema != nil {
		values, e := serdejson.Parse(raw, *field.Schema)
		if e != nil {
			return nil, e
		}
		return sourceFieldsJSON(values, *field.Schema)
	}
	if field.Kind != serdejson.Array || field.Element == nil {
		return raw, nil
	}
	// Splitting with the source typed visitor avoids encoding/json's independent
	// 10000-level scan of an ignored value inside a recognized array element.
	var out bytes.Buffer
	out.WriteByte('[')
	pos := 1
	first := true
	for {
		for pos < len(raw) && sourceJSONSpace(raw[pos]) {
			pos++
		}
		if pos >= len(raw) {
			return nil, errors.New("validated source array ended before its delimiter")
		}
		if raw[pos] == ']' {
			out.WriteByte(']')
			return out.Bytes(), nil
		}
		value, n, e := serdejson.DecodeFieldPrefix(raw[pos:], *field.Element)
		if e != nil {
			return nil, e
		}
		canonical, e2 := sourceFieldJSON(value, *field.Element)
		if e2 != nil {
			return nil, e2
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		out.Write(canonical)
		pos += n
		for pos < len(raw) && sourceJSONSpace(raw[pos]) {
			pos++
		}
		if pos < len(raw) && raw[pos] == ',' {
			pos++
		}
	}
}
func sourceJSONSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }
