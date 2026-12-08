package skillmodel

import (
	"bytes"
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"reflect"
)

// Marshal preserves direct source DTO field order, Vec empty arrays and typed
// floating point kinds. Arbitrary Value fields retain their own ordered shape.
func Marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	e := writeDTO(&b, reflect.ValueOf(v))
	return b.Bytes(), e
}
func writeDTO(b *bytes.Buffer, v reflect.Value) error {
	if !v.IsValid() {
		b.WriteString("null")
		return nil
	}
	if v.Kind() == reflect.Interface {
		raw, e := orderedjson.Marshal(v.Interface())
		if e == nil {
			b.Write(raw)
		}
		return e
	}
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			b.WriteString("null")
			return nil
		}
		return writeDTO(b, v.Elem())
	}
	if v.Type() == chronoType {
		raw, e := json.Marshal(v.Interface())
		if e == nil {
			b.Write(raw)
		}
		return e
	}
	switch v.Kind() {
	case reflect.Struct:
		b.WriteByte('{')
		for i := 0; i < v.NumField(); i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			key, _ := orderedjson.Marshal(v.Type().Field(i).Tag.Get("json"))
			b.Write(key)
			b.WriteByte(':')
			if e := writeDTO(b, v.Field(i)); e != nil {
				return e
			}
		}
		b.WriteByte('}')
		return nil
	case reflect.Slice:
		b.WriteByte('[')
		for i := 0; i < v.Len(); i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			if e := writeDTO(b, v.Index(i)); e != nil {
				return e
			}
		}
		b.WriteByte(']')
		return nil
	case reflect.Float64:
		b.Write(serdejson.MarshalFloat64(v.Float()))
		return nil
	case reflect.Float32:
		b.Write(serdejson.MarshalFloat32(float32(v.Float())))
		return nil
	default:
		raw, e := orderedjson.Marshal(v.Interface())
		if e == nil {
			b.Write(raw)
		}
		return e
	}
}
