package vault

import (
	"bytes"
	"encoding/json"
	"otto/internal/serdejson"
)

// jsonValue is the materialized serde_json::Value stored in note metadata:
// duplicate keys collapse, keys sort and typed numeric values are rendered.
func jsonValue(raw []byte) (json.RawMessage, error) {
	if _, e := serdejson.ParseValue(raw); e != nil {
		return nil, e
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if e := dec.Decode(&v); e != nil {
		return nil, e
	}
	var walk func(any) (any, error)
	walk = func(v any) (any, error) {
		switch x := v.(type) {
		case json.Number:
			return serdejson.NormalizeNumber(string(x))
		case []any:
			for i, c := range x {
				q, e := walk(c)
				if e != nil {
					return nil, e
				}
				x[i] = q
			}
		case map[string]any:
			for k, c := range x {
				q, e := walk(c)
				if e != nil {
					return nil, e
				}
				x[k] = q
			}
		}
		return v, nil
	}
	v, e := walk(v)
	if e != nil {
		return nil, e
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if e = enc.Encode(v); e != nil {
		return nil, e
	}
	return json.RawMessage(bytes.TrimSuffix(out.Bytes(), []byte{'\n'})), nil
}
