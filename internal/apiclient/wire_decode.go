package apiclient

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"otto/internal/serdejson"
	"reflect"
	"strings"
)

// decodeWireFields retains Serde's exact field names and duplicate-known-field
// rejection. encoding/json alone accepts case-insensitive matches and last-wins
// duplicates, which can silently change a request's method or credentials.
func decodeWireFields(data []byte, kind reflect.Type) (map[string]json.RawMessage, error) {
	allowed := map[string]bool{}
	for i := 0; i < kind.NumField(); i++ {
		tag := strings.Split(kind.Field(i).Tag.Get("json"), ",")[0]
		if tag != "" && tag != "-" {
			allowed[tag] = true
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if token != json.Delim('{') {
		return nil, fmt.Errorf("expected an object")
	}
	fields := map[string]json.RawMessage{}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		name, ok := key.(string)
		if !ok {
			return nil, fmt.Errorf("expected a field name")
		}
		var value json.RawMessage
		if err = decoder.Decode(&value); err != nil {
			return nil, err
		}
		if allowed[name] {
			if _, seen := fields[name]; seen {
				return nil, fmt.Errorf("duplicate field `%s`", name)
			}
			fields[name] = value
		}
	}
	if _, err = decoder.Token(); err != nil {
		return nil, err
	}
	if _, err = decoder.Token(); err != io.EOF {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("trailing JSON data")
	}
	return fields, nil
}

// decodeWireValue retains serde_json integer precision and floating number kinds.
func decodeWireValue(data []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	value, err := normalizeValue(value)
	if err != nil {
		return err
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err = encoder.Encode(value); err != nil {
		return err
	}
	decoder = json.NewDecoder(&encoded)
	decoder.UseNumber()
	return decoder.Decode(out)
}
func normalizeValue(value any) (any, error) {
	switch v := value.(type) {
	case json.Number:
		return serdejson.NormalizeNumber(string(v))
	case []any:
		copy := make([]any, len(v))
		for i, item := range v {
			next, err := normalizeValue(item)
			if err != nil {
				return nil, err
			}
			copy[i] = next
		}
		return copy, nil
	case map[string]any:
		copy := make(map[string]any, len(v))
		for key, item := range v {
			next, err := normalizeValue(item)
			if err != nil {
				return nil, err
			}
			copy[key] = next
		}
		return copy, nil
	}
	return value, nil
}
