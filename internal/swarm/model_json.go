package swarm

import (
	"encoding/json"
	"reflect"
	"strings"

	"otto/internal/orderedjson"
	"otto/internal/swarmrepo"
)

// Only Swarm's known typed response records need projection here. Their f64
// fields remain f64 for orderedjson's existing Serde serializer. Selected
// json.RawMessage Values and other model MarshalJSON implementations stay
// opaque: no fresh parser or number-kind conversion touches those boundaries.
// MarshalModelJSON serializes Swarm's typed source records without converting
// known f64 fields into integer Values or reparsing selected raw Values.
func MarshalModelJSON(value any) ([]byte, error) { return orderedjson.Marshal(modelJSONValue(value)) }

func modelJSONValue(value any) any {
	if value == nil {
		return nil
	}
	switch value.(type) {
	case json.RawMessage, *json.RawMessage:
		return value
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return nil
		}
		if v.Elem().Kind() == reflect.Float64 {
			return v.Elem().Float()
		}
		switch value.(type) {
		case *swarmrepo.Swarm, *swarmrepo.SwarmRun, *swarmrepo.SwarmGoal, *SwarmDetail, *SwarmCounts, *SwarmPreset:
			return modelJSONValue(v.Elem().Interface())
		}
		return value
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			return nil
		}
		out := make([]any, v.Len())
		for i := range out {
			out[i] = modelJSONValue(v.Index(i).Interface())
		}
		return out
	}
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, x := range typed {
			out[k] = modelJSONValue(x)
		}
		return out
	case swarmrepo.Swarm, swarmrepo.SwarmRun, swarmrepo.SwarmGoal, SwarmDetail, SwarmCounts, SwarmPreset:
		out := orderedjson.New()
		typ := v.Type()
		for i := 0; i < v.NumField(); i++ {
			field := typ.Field(i)
			if field.PkgPath != "" {
				continue
			}
			tag := strings.Split(field.Tag.Get("json"), ",")[0]
			if tag == "-" {
				continue
			}
			child := modelJSONValue(v.Field(i).Interface())
			if field.Anonymous && tag == "" {
				if flattened, ok := child.(*orderedjson.Object); ok {
					flattened.Range(func(k string, x any) bool { out.Set(k, x); return true })
					continue
				}
			}
			if tag == "" {
				tag = field.Name
			}
			out.Set(tag, child)
		}
		return out
	}
	return value
}
