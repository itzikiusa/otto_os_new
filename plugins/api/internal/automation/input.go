package automation

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// The host's JSON serializer preserves object order. Order is visible in
// assertion labels and when an extracted object is interpolated in a later
// request, so keep exactly the transport order for those values.
type object struct {
	keys   []string
	values map[string]any
}

func (o *object) insert(name string, value any) {
	if _, present := o.values[name]; !present {
		o.keys = append(o.keys, name)
	}
	o.values[name] = value
}

func fields(v any) map[string]any {
	if obj, ok := v.(*object); ok {
		return obj.values
	}
	return nil
}

func (o object) MarshalJSON() ([]byte, error) {
	var encoded strings.Builder
	encoded.WriteByte('{')
	for i, key := range o.keys {
		if i != 0 {
			encoded.WriteByte(',')
		}
		encoded.WriteString(nativeJSON(key))
		encoded.WriteByte(':')
		encoded.WriteString(nativeJSON(o.values[key]))
	}
	encoded.WriteByte('}')
	return []byte(encoded.String()), nil
}

func readStep(frame json.RawMessage) (step, error) {
	decoder := json.NewDecoder(bytes.NewReader(frame))
	decoder.UseNumber()
	root, err := readValue(decoder)
	row := fields(root)
	if err != nil || row == nil {
		return step{}, errors.New("invalid automation input")
	}
	assertions, _ := row["assertions"].([]any)
	extract, _ := row["extract"].([]any)
	headers, _ := row["headers"].([]any)
	bodyText, _ := row["body_text"].(string)
	status, _ := row["status"].(json.Number)
	code, statusErr := strconv.ParseUint(string(status), 10, 16)
	var knownStatus any
	if statusErr == nil {
		knownStatus = integer(int64(code))
	}
	dur, _ := row["duration_ms"].(json.Number)
	duration, _ := dur.Int64()
	return step{
		assertions: assertions, extract: extract, status: knownStatus,
		duration: integer(duration), body: row["body"], bodyText: bodyText, headers: headers,
	}, nil
}

func readValue(d *json.Decoder) (any, error) {
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		obj := &object{values: make(map[string]any)}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return nil, err
			}
			name, _ := key.(string)
			value, err := readValue(d)
			if err != nil {
				return nil, err
			}
			obj.insert(name, value)
		}
		_, err = d.Token()
		return obj, err
	case json.Delim('['):
		values := make([]any, 0)
		for d.More() {
			value, err := readValue(d)
			if err != nil {
				return nil, err
			}
			values = append(values, value)
		}
		_, err = d.Token()
		return values, err
	default:
		return token, nil
	}
}
