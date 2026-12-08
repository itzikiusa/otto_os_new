package skillmodel

import (
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/orderedjson"
	"reflect"
	"strconv"
)

// ToValue is the source serde_json::to_value boundary for these concrete DTOs.
// It preserves chosen f64 bits and widens f32 into Value's f64 representation;
// serializing then parsing JSON would run the source numeric parser again.
func ToValue(v any) (any, error) { return dtoValue(reflect.ValueOf(v)) }
func dtoValue(v reflect.Value) (any, error) {
	if !v.IsValid() {
		return nil, nil
	}
	if v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil, nil
		}
		return orderedjson.Clone(v.Interface()), nil
	}
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil, nil
		}
		return dtoValue(v.Elem())
	}
	if v.Type() == chronoType {
		raw, e := json.Marshal(v.Interface())
		if e != nil {
			return nil, e
		}
		var s string
		e = json.Unmarshal(raw, &s)
		return s, e
	}
	switch v.Kind() {
	case reflect.Struct:
		o := orderedjson.New()
		for i := 0; i < v.NumField(); i++ {
			key := v.Type().Field(i).Tag.Get("json")
			if key == "" {
				return nil, fmt.Errorf("unsupported source skill DTO field %s", v.Type().Field(i).Name)
			}
			x, e := dtoValue(v.Field(i))
			if e != nil {
				return nil, e
			}
			o.Set(key, x)
		}
		return o, nil
	case reflect.Slice:
		a := make([]any, v.Len())
		for i := range a {
			x, e := dtoValue(v.Index(i))
			if e != nil {
				return nil, e
			}
			a[i] = x
		}
		return a, nil
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		if math.IsInf(f, 0) || math.IsNaN(f) {
			return nil, nil
		}
		return f, nil
	case reflect.String:
		return v.String(), nil
	case reflect.Bool:
		return v.Bool(), nil
	case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uint:
		return json.Number(strconv.FormatUint(v.Uint(), 10)), nil
	case reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Int:
		return json.Number(strconv.FormatInt(v.Int(), 10)), nil
	default:
		return nil, fmt.Errorf("unsupported source skill DTO value %s", v.Type())
	}
}
