package apiclient

import (
	"bytes"
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"reflect"
	"sort"
)

// Values retain their public map/array DTO view for callers. This private,
// immutable tree belongs to that DTO and retains source Value insertion order
// and materialized numeric bits. No raw-input authority/global map is involved.
type requestValueOrder struct{ headers, query, auth any }

func captureRequestValues(fields map[string]json.RawMessage) (requestValueOrder, error) {
	var result requestValueOrder
	for _, field := range []struct {
		name   string
		target *any
	}{{"headers", &result.headers}, {"query", &result.query}, {"auth", &result.auth}} {
		raw, ok := fields[field.name]
		if !ok {
			continue
		}
		value, err := orderedjson.Decode(raw)
		if err != nil {
			return result, err
		}
		*field.target = ownRequestField(value)
	}
	return result, nil
}

// Each field holds strong references to the public maps it created. The public
// reflect Map identity API is used only for equality, never pointer arithmetic,
// dereference or mutation. This read-only association belongs to one DTO; removed
// maps cannot be collected/reused until that DTO's retained field is released.
type requestMapLayout struct {
	view   map[string]any
	layout *orderedjson.Object
}
type ownedRequestField struct {
	source  any
	view    any
	maps    map[any]requestMapLayout
	numbers map[json.Number]any
}

func ownRequestField(source any) *ownedRequestField {
	field := &ownedRequestField{source: source, maps: map[any]requestMapLayout{}, numbers: map[json.Number]any{}}
	field.view = field.publicView(source)
	return field
}
func (field *ownedRequestField) publicView(value any) any {
	switch v := value.(type) {
	case *orderedjson.Object:
		result := make(map[string]any, v.Len())
		field.maps[reflect.ValueOf(result).UnsafePointer()] = requestMapLayout{view: result, layout: v}
		v.Range(func(k string, x any) bool { result[k] = field.publicView(x); return true })
		return result
	case []any:
		result := make([]any, len(v))
		for i, x := range v {
			result[i] = field.publicView(x)
		}
		return result
	case float64:
		number := json.Number(serdejson.MarshalFloat64(v))
		field.numbers[number] = v
		return number
	case json.Number:
		field.numbers[v] = v
		return v
	default:
		return value
	}
}
func publicRequestValue(value any) any {
	if field, ok := value.(*ownedRequestField); ok {
		return field.view
	}
	switch v := value.(type) {
	case *orderedjson.Object, []any:
		return ownRequestField(value).view
	case float64:
		return json.Number(serdejson.MarshalFloat64(v))
	default:
		return value
	}
}
func (o requestValueOrder) assign(headers, query, auth *any) {
	*headers = publicRequestValue(o.headers)
	*query = publicRequestValue(o.query)
	*auth = publicRequestValue(o.auth)
}

// Reconcile current public mutations against the retained layout. Existing
// keys retain positions; removed keys disappear; scalar/auth replacements are
// current values. Go maps cannot disclose insertion order for brand-new keys,
// so those alone use the same deterministic fallback as prior Go callers.
func requestOrderedValue(current, retained any) any {
	if field, ok := retained.(*ownedRequestField); ok {
		return reconcileRequestValue(current, field.source, field)
	}
	return reconcileRequestValue(current, retained, nil)
}
func reconcileRequestValue(current, retained any, field *ownedRequestField) any {
	switch v := current.(type) {
	case map[string]any:
		if v == nil {
			return nil
		}
		if field != nil {
			if own, ok := field.maps[reflect.ValueOf(v).UnsafePointer()]; ok {
				retained = own.layout
			}
		}
		result := orderedjson.New()
		seen := make(map[string]bool, len(v))
		if old, ok := retained.(*orderedjson.Object); ok {
			old.Range(func(k string, x any) bool {
				if next, exists := v[k]; exists {
					result.Set(k, reconcileRequestValue(next, x, field))
					seen[k] = true
				}
				return true
			})
		}
		keys := make([]string, 0, len(v))
		for k := range v {
			if !seen[k] {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			result.Set(k, reconcileRequestValue(v[k], nil, field))
		}
		return result
	case []any:
		if v == nil {
			return nil
		}
		old, _ := retained.([]any)
		result := make([]any, len(v))
		for i, x := range v {
			var previous any
			if i < len(old) {
				previous = old[i]
			}
			result[i] = reconcileRequestValue(x, previous, field)
		}
		return result
	default:
		if number, ok := current.(json.Number); ok && field != nil {
			if materialized, ok := field.numbers[number]; ok {
				return materialized
			}
		}
		if reflect.DeepEqual(current, publicRequestValue(retained)) {
			return retained
		}
		return current
	}
}
func requestValueText(current, retained any) string {
	raw, err := orderedjson.Marshal(requestOrderedValue(current, retained))
	if err != nil {
		return jsonText(current)
	}
	return string(raw)
}

// JSON field wrapper also keeps source f64 encoding for scalar Values, not just
// objects with a MarshalJSON method. The typed DTO's outer field order remains.
type serializedRequestValue struct{ current, retained any }

func (v serializedRequestValue) MarshalJSON() ([]byte, error) {
	return orderedjson.Marshal(requestOrderedValue(v.current, v.retained))
}

func (v UpsertRequest) MarshalJSON() ([]byte, error) {
	type wire UpsertRequest
	next := wire(v)
	next.Headers = serializedRequestValue{v.Headers, v.valueOrder.headers}
	next.Query = serializedRequestValue{v.Query, v.valueOrder.query}
	next.Auth = serializedRequestValue{v.Auth, v.valueOrder.auth}
	return marshalRequestDTO(next)
}
func (v ExecuteRequest) MarshalJSON() ([]byte, error) {
	type wire ExecuteRequest
	next := wire(v)
	next.Headers = serializedRequestValue{v.Headers, v.valueOrder.headers}
	next.Query = serializedRequestValue{v.Query, v.valueOrder.query}
	next.Auth = serializedRequestValue{v.Auth, v.valueOrder.auth}
	return marshalRequestDTO(next)
}
func (v Request) MarshalJSON() ([]byte, error) {
	type wire Request
	next := wire(v)
	next.Headers = serializedRequestValue{v.Headers, v.valueOrder.headers}
	next.Query = serializedRequestValue{v.Query, v.valueOrder.query}
	next.Auth = serializedRequestValue{v.Auth, v.valueOrder.auth}
	return marshalRequestDTO(next)
}

func marshalRequestDTO(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte{'\n'}), nil
}

// Source cloning keeps each moved object's layout and materialized number bits.
// Only a shared Marshal-produced projection uses DecodeMaterialized here; raw
// HTTP/DB/VM bytes always enter through the source-validating Decode boundary.
func cloneRequestField(current, retained any) any {
	value := requestOrderedValue(current, retained)
	if raw, err := orderedjson.Marshal(value); err == nil {
		if projected, err := orderedjson.DecodeMaterialized(raw); err == nil {
			value = projected
		}
	}
	return ownRequestField(value)
}
func cloneRequestValueOrder(headers, query, auth any, order requestValueOrder) requestValueOrder {
	return requestValueOrder{headers: cloneRequestField(headers, order.headers), query: cloneRequestField(query, order.query), auth: cloneRequestField(auth, order.auth)}
}

// Named producer insertions carry their actual source order, unlike arbitrary
// newly-created Go-map keys. Existing entries remain at their original slots.
func appendRequestFieldKeys(retained any, keys ...string) any {
	field, ok := retained.(*ownedRequestField)
	if !ok {
		return retained
	}
	original, ok := field.source.(*orderedjson.Object)
	if !ok {
		return retained
	}
	copy := orderedjson.Clone(original).(*orderedjson.Object)
	for _, key := range keys {
		if _, exists := copy.Get(key); !exists {
			copy.Set(key, nil)
		}
	}
	return ownRequestField(copy)
}
