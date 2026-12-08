package plan

import (
	"bytes"
	"encoding/json"
)

// The daemon serializes serde_json values with insertion order. MySQL walks
// object members in that order and MongoDB shows the original JSON key order.
type value struct {
	raw    []byte
	scalar json.Token
	fields []field
	items  []value
}

type field struct {
	key   string
	value value
}

func decodeValue(decoder *json.Decoder, raw []byte) (value, error) {
	start := decoder.InputOffset()
	token, err := decoder.Token()
	if err != nil {
		return value{}, err
	}

	var v value
	switch token {
	case json.Delim('{'):
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return value{}, err
			}
			child, err := decodeValue(decoder, raw)
			if err != nil {
				return value{}, err
			}
			v.fields = append(v.fields, field{key.(string), child})
		}
		if _, err := decoder.Token(); err != nil {
			return value{}, err
		}
	case json.Delim('['):
		for decoder.More() {
			child, err := decodeValue(decoder, raw)
			if err != nil {
				return value{}, err
			}
			v.items = append(v.items, child)
		}
		if _, err := decoder.Token(); err != nil {
			return value{}, err
		}
	default:
		v.scalar = token
	}
	v.raw = bytes.TrimLeft(raw[start:decoder.InputOffset()], " \t\n\r,:")
	return v, nil
}

// get selects the first present field, even when its value is null.
func (v value) get(keys ...string) value {
	for _, key := range keys {
		for _, field := range v.fields {
			if field.key == key {
				return field.value
			}
		}
	}
	return value{}
}

func (v value) orElse(fallback value) value {
	if v.raw != nil {
		return v
	}
	return fallback
}

func (v value) text() *string {
	if text, ok := v.scalar.(string); ok {
		return &text
	}
	return nil
}

func (v value) textOr(fallback string) string {
	if text, ok := v.scalar.(string); ok {
		return text
	}
	return fallback
}

func (v value) number() *float64 {
	if number, ok := v.scalar.(json.Number); ok {
		if f, err := number.Float64(); err == nil {
			return &f
		}
	}
	return nil
}

func (v value) hasFlag(key string) bool {
	for _, field := range v.fields {
		if field.key == key && field.value.scalar == true {
			return true
		}
		if field.value.hasFlag(key) {
			return true
		}
	}
	for _, item := range v.items {
		if item.hasFlag(key) {
			return true
		}
	}
	return false
}
