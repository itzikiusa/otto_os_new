package skillmodel

import (
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"reflect"
	"strconv"
	"strings"
)

// FromValue is source serde_json::from_value: validation shares the existing
// typed Content visitor and assignment retains already materialized float bits.
// It never reparses a Value's decimal representation with the source scanner.
func FromValue[T any](value any) (T, error) {
	var out T
	t := reflect.TypeFor[T]()
	if _, e := serdejson.ParseContentValue(value, schemaFor(t, t.Name())); e != nil {
		return out, e
	}
	e := assignSourceValue(reflect.ValueOf(&out).Elem(), value)
	return out, e
}
func valueField(v any, key string) (any, bool) {
	switch o := v.(type) {
	case *orderedjson.Object:
		return o.Get(key)
	case map[string]any:
		x, ok := o[key]
		return x, ok
	}
	return nil, false
}
func assignSourceValue(dst reflect.Value, value any) error {
	if dst.Kind() == reflect.Pointer {
		if value == nil {
			dst.SetZero()
			return nil
		}
		dst.Set(reflect.New(dst.Type().Elem()))
		return assignSourceValue(dst.Elem(), value)
	}
	if dst.Kind() == reflect.Interface {
		if value == nil {
			dst.SetZero()
		} else {
			dst.Set(reflect.ValueOf(orderedjson.Clone(value)))
		}
		return nil
	}
	if dst.Type() == chronoType {
		s, ok := value.(string)
		if !ok {
			return fmt.Errorf("invalid source date value")
		}
		v, e := chronotime.ParseSerdeDateTime(s)
		if e == nil {
			dst.Set(reflect.ValueOf(v))
		}
		return e
	}
	switch dst.Kind() {
	case reflect.Struct:
		for i := 0; i < dst.NumField(); i++ {
			field := dst.Type().Field(i)
			v, ok := valueField(value, field.Tag.Get("json"))
			if !ok {
				setDefault(dst.Field(i), defaults[dst.Type().Name()][field.Tag.Get("json")])
				continue
			}
			if e := assignSourceValue(dst.Field(i), v); e != nil {
				return e
			}
		}
		return nil
	case reflect.Slice:
		values, ok := value.([]any)
		if !ok {
			return fmt.Errorf("invalid source array value")
		}
		dst.Set(reflect.MakeSlice(dst.Type(), len(values), len(values)))
		for i, v := range values {
			if e := assignSourceValue(dst.Index(i), v); e != nil {
				return e
			}
		}
		return nil
	case reflect.String:
		s, ok := value.(string)
		if !ok {
			return fmt.Errorf("invalid source string value")
		}
		dst.SetString(s)
		return nil
	case reflect.Bool:
		b, ok := value.(bool)
		if !ok {
			return fmt.Errorf("invalid source boolean value")
		}
		dst.SetBool(b)
		return nil
	case reflect.Float32, reflect.Float64:
		var f float64
		switch n := value.(type) {
		case float64:
			f = n
		case float32:
			f = float64(n)
		case json.Number:
			s := string(n)
			if !strings.ContainsAny(s, ".eE") {
				if strings.HasPrefix(s, "-") {
					i, e := strconv.ParseInt(s, 10, 64)
					if e != nil {
						return e
					}
					if dst.Kind() == reflect.Float32 {
						dst.SetFloat(float64(float32(i)))
						return nil
					}
					f = float64(i)
				} else {
					u, e := strconv.ParseUint(s, 10, 64)
					if e != nil {
						return e
					}
					if dst.Kind() == reflect.Float32 {
						dst.SetFloat(float64(float32(u)))
						return nil
					}
					f = float64(u)
				}
			} else {
				var e error
				f, e = strconv.ParseFloat(s, 64)
				if e != nil {
					return e
				}
			}
		default:
			rv := reflect.ValueOf(value)
			switch rv.Kind() {
			case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
				if dst.Kind() == reflect.Float32 {
					dst.SetFloat(float64(float32(rv.Int())))
					return nil
				}
				f = float64(rv.Int())
			case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
				if dst.Kind() == reflect.Float32 {
					dst.SetFloat(float64(float32(rv.Uint())))
					return nil
				}
				f = float64(rv.Uint())
			default:
				return fmt.Errorf("invalid source numeric value")
			}
		}
		dst.SetFloat(f)
		return nil
	default:
		// Integer bounds and enum membership were already checked by Content. The
		// standard decoder here consumes one scalar only, without float arithmetic.
		raw, e := orderedjson.Marshal(value)
		if e != nil {
			return e
		}
		return json.Unmarshal(raw, dst.Addr().Interface())
	}
}
