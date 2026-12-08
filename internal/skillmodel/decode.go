package skillmodel

import (
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"reflect"
	"strconv"
)

var chronoType = reflect.TypeOf(chronotime.Time{})
var statusType = reflect.TypeOf(SkillEvalStatus(""))

// The source DTO schemas are derived from the concrete source field types and
// explicit serde(default) declarations; syntax, duplicates and tuple/map
// visitors stay in the existing shared Serde parser.
func schemaFor(t reflect.Type, name string) serdejson.Schema {
	s := serdejson.Schema{Name: name}
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		key := sf.Tag.Get("json")
		f := fieldFor(sf.Type)
		f.Name = key
		d := defaults[name][key]
		f.Default = d != ""
		f.Required = !f.Nullable && !f.Default
		s.Fields = append(s.Fields, f)
	}
	return s
}
func fieldFor(t reflect.Type) serdejson.Field {
	if t.Kind() == reflect.Pointer {
		f := fieldFor(t.Elem())
		f.Nullable = true
		return f
	}
	if t == chronoType {
		return serdejson.Field{Kind: serdejson.String, Validate: func(raw json.RawMessage) error {
			var s string
			if e := json.Unmarshal(raw, &s); e != nil {
				return e
			}
			_, e := chronotime.ParseSerdeDateTime(s)
			return e
		}}
	}
	if t == statusType {
		return serdejson.Field{Kind: serdejson.Enum, Variants: skillEvalStatusVariants}
	}
	switch t.Kind() {
	case reflect.String:
		return serdejson.Field{Kind: serdejson.String}
	case reflect.Bool:
		return serdejson.Field{Kind: serdejson.Bool}
	case reflect.Uint8:
		return serdejson.Field{Kind: serdejson.Uint8}
	case reflect.Uint32:
		return serdejson.Field{Kind: serdejson.Uint32}
	case reflect.Uint64:
		return serdejson.Field{Kind: serdejson.Uint64}
	case reflect.Float32, reflect.Float64:
		return serdejson.Field{Kind: serdejson.Float64}
	case reflect.Slice:
		e := fieldFor(t.Elem())
		return serdejson.Field{Kind: serdejson.Array, Element: &e}
	case reflect.Struct:
		s := schemaFor(t, t.Name())
		return serdejson.Field{Kind: serdejson.Struct, Schema: &s}
	case reflect.Interface:
		return serdejson.Field{Kind: serdejson.Value}
	default:
		panic("unsupported source skill DTO field: " + t.String())
	}
}
func decodeDTO(raw []byte, dst any, name string) error {
	v := reflect.ValueOf(dst).Elem()
	s := schemaFor(v.Type(), name)
	fields, e := serdejson.Parse(raw, s)
	if e != nil {
		return e
	}
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		key := v.Type().Field(i).Tag.Get("json")
		value, present := fields[key]
		if !present {
			setDefault(f, defaults[name][key])
			continue
		}
		if e := decodeField(value, f); e != nil {
			return fmt.Errorf("%s: %w", key, e)
		}
	}
	return nil
}
func decodeField(raw []byte, v reflect.Value) error {
	if v.Kind() == reflect.Pointer {
		if string(raw) == "null" {
			v.SetZero()
			return nil
		}
		v.Set(reflect.New(v.Type().Elem()))
		return decodeField(raw, v.Elem())
	}

	if v.Kind() == reflect.Interface {
		x, e := orderedjson.Decode(raw)
		if e == nil && x != nil {
			v.Set(reflect.ValueOf(x))
		}
		return e
	}
	if v.Kind() == reflect.Float32 {
		f, e := serdejson.ParseFloat32Number(raw)
		if e != nil {
			return e
		}
		v.SetFloat(float64(f))
		return nil
	}
	if v.Kind() == reflect.Float64 {
		n, e := serdejson.NormalizeNumber(string(raw))
		if e != nil {
			return e
		}
		f, e := strconv.ParseFloat(string(n), 64)
		if e != nil {
			return e
		}
		v.SetFloat(f)
		return nil
	}

	// Nested DTOs own the same typed visitor through their UnmarshalJSON; no
	// raw Value prepass can change early duplicate/typed error precedence.
	return json.Unmarshal(raw, v.Addr().Interface())
}
func setDefault(v reflect.Value, d string) {
	if d == "" {
		return
	}
	if v.Kind() == reflect.Slice {
		v.Set(reflect.MakeSlice(v.Type(), 0, 0))
		return
	}
	switch d {
	case "default_iterations":
		v.SetUint(2)
	case "default_validator_passes":
		v.SetUint(1)
	case "default_promote_min_score":
		v.SetFloat(80)
	case "default_true":
		v.SetBool(true)
	default:
		if v.Type() == reflect.TypeOf(ScoreWeights{}) {
			v.Set(reflect.ValueOf(DefaultScoreWeights()))
		}
	}
}
func DefaultScoreWeights() ScoreWeights {
	return ScoreWeights{Tests: .35, Lint: .10, Diff: .15, Review: .25, Human: .15}
}
