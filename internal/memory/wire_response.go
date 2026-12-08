package memory

import (
	"fmt"
	"math"
	"otto/internal/orderedjson"
	"reflect"
	"strconv"
	"strings"
)

type memoryWireF32 float32

func (v memoryWireF32) MarshalJSON() ([]byte, error) {
	f := float64(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return []byte("null"), nil
	}
	s := strconv.FormatFloat(f, 'e', -1, 32)
	i := strings.IndexByte(s, 'e')
	exp, _ := strconv.Atoi(s[i+1:])
	if exp >= -5 && exp <= 15 {
		s = strconv.FormatFloat(f, 'f', -1, 32)
		if !strings.ContainsRune(s, '.') {
			s += ".0"
		}
	} else {
		e := strconv.Itoa(exp)
		if exp >= 0 {
			e = "+" + e
		}
		s = s[:i] + "e" + e
	}
	return []byte(s), nil
}

// MarshalWire handles trusted Memory DTOs without an intermediate JSON Value:
// f32 keeps its source shortest precision/kind and nonfinite values become null.
func MarshalWire(value any) ([]byte, error) {
	v, e := memoryWireValue(reflect.ValueOf(value))
	if e != nil {
		return nil, e
	}
	return orderedjson.Marshal(v)
}
func memoryWireValue(v reflect.Value) (any, error) {
	if !v.IsValid() {
		return nil, nil
	}
	if v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil, nil
		}
		return memoryWireValue(v.Elem())
	}
	switch v.Kind() {
	case reflect.Struct:
		o := orderedjson.New()
		t := v.Type()
		for i := 0; i < v.NumField(); i++ {
			name := strings.Split(t.Field(i).Tag.Get("json"), ",")[0]
			if name == "-" {
				continue
			}
			if name == "" {
				name = t.Field(i).Name
			}
			x, e := memoryWireValue(v.Field(i))
			if e != nil {
				return nil, e
			}
			o.Set(name, x)
		}
		return o, nil
	case reflect.Slice:
		if v.IsNil() {
			return nil, nil
		}
		a := make([]any, v.Len())
		for i := range a {
			x, e := memoryWireValue(v.Index(i))
			if e != nil {
				return nil, e
			}
			a[i] = x
		}
		return a, nil
	case reflect.String:
		return v.String(), nil
	case reflect.Bool:
		return v.Bool(), nil
	case reflect.Int, reflect.Int64:
		return v.Int(), nil
	case reflect.Uint, reflect.Uint64:
		return v.Uint(), nil
	case reflect.Float32:
		return memoryWireF32(v.Float()), nil
	default:
		return nil, fmt.Errorf("unsupported Memory wire kind %s", v.Kind())
	}
}
