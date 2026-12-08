package k8s

import (
	"bytes"
	"encoding/json"

	"otto/internal/serdejson"
)

func DecodeMonitorValue(raw []byte) (any, error) {
	checked, e := serdejson.ParseValue(raw)
	if e != nil {
		return nil, e
	}
	decoder := json.NewDecoder(bytes.NewReader(checked))
	decoder.UseNumber()
	var value any
	if e = decoder.Decode(&value); e != nil {
		return nil, e
	}
	var normalize func(any) (any, error)
	normalize = func(value any) (any, error) {
		switch v := value.(type) {
		case json.Number:
			return serdejson.NormalizeNumber(v.String())
		case []any:
			for i, item := range v {
				var e error
				v[i], e = normalize(item)
				if e != nil {
					return nil, e
				}
			}
		case map[string]any:
			for key, item := range v {
				var e error
				v[key], e = normalize(item)
				if e != nil {
					return nil, e
				}
			}
		}
		return value, nil
	}
	return normalize(value)
}
