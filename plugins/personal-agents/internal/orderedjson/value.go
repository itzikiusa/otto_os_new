// Package orderedjson retains insertion order for source serde_json Values.
// Objects own their entries; no global identity table or hidden map keys exist.
package orderedjson

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/itzikiusa/otto-plugin-personal-agents/internal/serdejson"
	"sort"
	"strconv"
	"strings"
)

type Entry struct {
	Key   string
	Value any
}
type Object struct {
	entries []Entry
	index   map[string]int
}

func New() *Object { return &Object{index: make(map[string]int)} }
func (o *Object) Len() int {
	if o == nil {
		return 0
	}
	return len(o.entries)
}
func (o *Object) Get(key string) (any, bool) {
	if o == nil {
		return nil, false
	}
	i, ok := o.index[key]
	if !ok {
		return nil, false
	}
	return o.entries[i].Value, true
}

// Set replaces an existing value in its original position, as IndexMap does.
func (o *Object) Set(key string, value any) {
	if o.index == nil {
		o.index = make(map[string]int)
	}
	if i, ok := o.index[key]; ok {
		o.entries[i].Value = value
		return
	}
	o.index[key] = len(o.entries)
	o.entries = append(o.entries, Entry{key, value})
}
func (o *Object) Range(visit func(string, any) bool) {
	if o != nil {
		for _, e := range o.entries {
			if !visit(e.Key, e.Value) {
				return
			}
		}
	}
}
func (o *Object) MarshalJSON() ([]byte, error) { return Marshal(o) }

// Decode delegates all acceptance rules to the shared source serde validator.
// Token decoding only builds the already-validated tree; it adds no size limit.
func Decode(raw []byte) (any, error) {
	if _, err := serdejson.ParseValue(raw); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	return read(decoder)
}
func read(d *json.Decoder) (any, error) {
	return readWithNumber(d, sourceNumber)
}

// The same ordered walker serves source input and a trusted serialized Value.
// Only the numeric boundary differs: materialized f64 bits must not pass
// through the approximate source decimal parser for a second time.
func readWithNumber(d *json.Decoder, number func(json.Number) (any, error)) (any, error) {
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch v := token.(type) {
	case json.Delim:
		if v == '{' {
			o := New()
			for d.More() {
				key, err := d.Token()
				if err != nil {
					return nil, err
				}
				value, err := readWithNumber(d, number)
				if err != nil {
					return nil, err
				}
				o.Set(key.(string), value)
			}
			_, err = d.Token()
			return o, err
		}
		if v == '[' {
			a := []any{}
			for d.More() {
				value, err := readWithNumber(d, number)
				if err != nil {
					return nil, err
				}
				a = append(a, value)
			}
			_, err = d.Token()
			return a, err
		}
		return nil, fmt.Errorf("unexpected JSON delimiter")
	case json.Number:
		return number(v)
	default:
		return token, nil
	}
}

func sourceNumber(v json.Number) (any, error) {
	normalized, err := serdejson.NormalizeNumber(string(v))
	if err != nil {
		return nil, err
	}
	if strings.ContainsAny(string(normalized), ".eE") {
		// NormalizeNumber already materialized the source f64 and emitted its
		// shortest decimal. Recover those bits without parsing it a second
		// time through the source's approximate decimal parser.
		return strconv.ParseFloat(string(normalized), 64)
	}
	return normalized, nil
}
func Clone(value any) any {
	switch v := value.(type) {
	case *Object:
		o := New()
		v.Range(func(k string, x any) bool { o.Set(k, Clone(x)); return true })
		return o
	case map[string]any:
		o := make(map[string]any, len(v))
		for k, x := range v {
			o[k] = Clone(x)
		}
		return o
	case []any:
		o := make([]any, len(v))
		for i, x := range v {
			o[i] = Clone(x)
		}
		return o
	default:
		return value
	}
}
func Marshal(value any) ([]byte, error) {
	var b bytes.Buffer
	if err := write(&b, value); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
func write(b *bytes.Buffer, value any) error {
	switch v := value.(type) {
	case *Object:
		if v == nil {
			b.WriteString("null")
			return nil
		}
		b.WriteByte('{')
		var err error
		first := true
		v.Range(func(k string, x any) bool {
			if !first {
				b.WriteByte(',')
			}
			first = false
			err = write(b, k)
			if err != nil {
				return false
			}
			b.WriteByte(':')
			err = write(b, x)
			return err == nil
		})
		b.WriteByte('}')
		return err
	case map[string]any:
		if v == nil {
			b.WriteString("null")
			return nil
		}
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := write(b, k); err != nil {
				return err
			}
			b.WriteByte(':')
			if err := write(b, v[k]); err != nil {
				return err
			}
		}
		b.WriteByte('}')
		return nil
	case []any:
		if v == nil {
			b.WriteString("null")
			return nil
		}
		b.WriteByte('[')
		for i, x := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := write(b, x); err != nil {
				return err
			}
		}
		b.WriteByte(']')
		return nil
	case json.Number:
		n, err := serdejson.NormalizeNumber(string(v))
		if err != nil {
			return err
		}
		b.WriteString(string(n))
		return nil
	case float32:
		return write(b, float64(v))
	case float64:
		b.Write(serdejson.MarshalFloat64(v))
		return nil
	default:
		var scalar bytes.Buffer
		encoder := json.NewEncoder(&scalar)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(value); err != nil {
			return err
		}
		raw := bytes.TrimSuffix(scalar.Bytes(), []byte{'\n'})
		b.Write(unescapeSeparators(raw))
		return nil
	}
}

// Keep serde's literal U+2028/U+2029 without changing escaped backslash text.
func unescapeSeparators(raw []byte) []byte {
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			if i+5 < len(raw) && raw[i+1] == 'u' && (string(raw[i+2:i+6]) == "2028" || string(raw[i+2:i+6]) == "2029") {
				out = append(out, 0xe2, 0x80, 0xa8+(raw[i+5]-'8'))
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

// Remove matches source serde_json Map::remove under preserve_order: the final
// entry fills the removed slot. Replacement via Set remains position-preserving.
func (o *Object) Remove(key string) (any, bool) {
	if o == nil {
		return nil, false
	}
	i, ok := o.index[key]
	if !ok {
		return nil, false
	}
	value := o.entries[i].Value
	last := len(o.entries) - 1
	if i != last {
		o.entries[i] = o.entries[last]
		o.index[o.entries[i].Key] = i
	}
	o.entries[last] = Entry{}
	o.entries = o.entries[:last]
	delete(o.index, key)
	return value, true
}
