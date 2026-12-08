// Package valuejson encodes the acyclic JSON values used by source MCP.
// It preserves serde_json scalar number kinds and Unicode escaping instead of
// allowing Go's HTML/JavaScript escaping to alter hashes or byte-budget counts.
package valuejson

import (
	"bytes"
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

func normalize(value any) (any, error) {
	switch v := value.(type) {
	case json.Number:
		return serdejson.NormalizeNumber(string(v))
	case float64:
		raw := strconv.FormatFloat(v, 'g', -1, 64)
		if !strings.ContainsAny(raw, ".eE") {
			raw += ".0"
		}
		return serdejson.NormalizeNumber(raw)
	case float32:
		return normalize(float64(v))
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			n, err := normalize(item)
			if err != nil {
				return nil, err
			}
			out[key] = n
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			n, err := normalize(item)
			if err != nil {
				return nil, err
			}
			out[i] = n
		}
		return out, nil
	}
	return value, nil
}
func Decode(raw []byte) (any, error) {
	if _, err := serdejson.ParseValue(raw); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return normalize(value)
}

// DecodeOrdered retains source object insertion order for order-sensitive ingress.
func DecodeOrdered(raw []byte) (any, error) { return orderedjson.Decode(raw) }
func Marshal(value any) ([]byte, error)     { return orderedjson.Marshal(value) }
func MarshalIndent(value any) ([]byte, error) {
	raw, err := Marshal(value)
	if err != nil {
		return nil, err
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, raw, "", "  "); err != nil {
		return nil, err
	}
	return pretty.Bytes(), nil
}
func restoreSeparators(raw []byte) []byte {
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			if i+5 < len(raw) && raw[i+1] == 'u' && (string(raw[i+2:i+6]) == "2028" || string(raw[i+2:i+6]) == "2029") {
				if raw[i+5] == '8' {
					out = append(out, 0xe2, 0x80, 0xa8)
				} else {
					out = append(out, 0xe2, 0x80, 0xa9)
				}
				i += 5
				continue
			}
			out = append(out, raw[i], raw[i+1])
			i++
			continue
		}
		out = append(out, raw[i])
	}
	return out
}
