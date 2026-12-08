package mongodb

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"math"
	"otto/internal/orderedjson"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func objectFields(value any) (jsonObject, bool) {
	switch v := value.(type) {
	case *orderedjson.Object:
		if v == nil {
			return nil, false
		}
		out := make(jsonObject, 0, v.Len())
		v.Range(func(k string, x any) bool { out = append(out, jsonField{k, x}); return true })
		return out, true
	case jsonObject:
		return v, true
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make(jsonObject, 0, len(v))
		for _, k := range keys {
			out = append(out, jsonField{k, v[k]})
		}
		return out, true
	}
	return nil, false
}
func objectMap(value any) (map[string]any, bool) {
	fields, ok := objectFields(value)
	if !ok {
		return nil, false
	}
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		out[f.Key] = f.Value
	}
	return out, true
}
func jsonToDocument(value any) (bson.D, error) {
	v, err := jsonToBSON(value)
	if err != nil {
		return nil, err
	}
	doc, ok := v.(bson.D)
	if !ok {
		return nil, fmt.Errorf("expected a JSON object")
	}
	return doc, nil
}
func jsonToBSON(value any) (any, error) {
	if fields, ok := objectFields(value); ok {
		if len(fields) == 1 {
			v, recognized, err := decodeEJSON(fields[0].Key, fields[0].Value)
			if recognized {
				return v, err
			}
		}
		if len(fields) == 2 {
			m, _ := objectMap(value)
			if _, ok := m["$code"]; ok {
				if _, ok = m["$scope"]; ok {
					return nativeEJSON(value)
				}
			}
		}
		doc := make(bson.D, 0, len(fields))
		for _, field := range fields {
			v, err := jsonToBSON(field.Value)
			if err != nil {
				return nil, err
			}
			doc = append(doc, bson.E{Key: field.Key, Value: v})
		}
		return doc, nil
	}
	switch v := value.(type) {
	case nil, string, bool:
		return v, nil
	case json.Number:
		if n, e := v.Int64(); e == nil {
			return n, nil
		}
		if !strings.ContainsAny(string(v), ".eE") {
			if _, e := strconv.ParseUint(string(v), 10, 64); e == nil {
				return nil, fmt.Errorf("integer exceeds BSON signed 64-bit range")
			}
		}
		f, e := v.Float64()
		return f, e
	case float64:
		return v, nil
	case float32:
		return float64(v), nil
	case int:
		return int64(v), nil
	case int64:
		return v, nil
	case int32:
		return int64(v), nil
	case uint64:
		if v > math.MaxInt64 {
			return nil, fmt.Errorf("integer exceeds BSON signed 64-bit range")
		}
		return int64(v), nil
	case []any:
		out := make(bson.A, len(v))
		for i, item := range v {
			decoded, e := jsonToBSON(item)
			if e != nil {
				return nil, e
			}
			out[i] = decoded
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unsupported JSON value %T", value)
	}
}
func ejsonString(v any, what string) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s expects a string", what)
	}
	return s, nil
}
func ejsonInt64(v any, what string) (int64, error) {
	var raw string
	switch n := v.(type) {
	case string:
		raw = n
	case json.Number:
		raw = string(n)
	case int:
		return int64(n), nil
	case int32:
		return int64(n), nil
	case int64:
		return n, nil
	case uint32:
		return int64(n), nil
	case uint64:
		if n <= math.MaxInt64 {
			return int64(n), nil
		}
		return 0, fmt.Errorf("%s is not an integer", what)
	default:
		return 0, fmt.Errorf("%s expects a number or numeric string", what)
	}
	n, e := strconv.ParseInt(raw, 10, 64)
	if e != nil {
		return 0, fmt.Errorf("%s is not an integer", what)
	}
	return n, nil
}
func nativeEJSON(value any) (any, error) {
	raw, err := orderedjson.Marshal(map[string]any{"value": value})
	if err != nil {
		return nil, err
	}
	var doc bson.D
	if err = bson.UnmarshalExtJSON(raw, false, &doc); err != nil {
		return nil, fmt.Errorf("invalid Extended JSON: %w", err)
	}
	if len(doc) != 1 {
		return nil, fmt.Errorf("invalid Extended JSON")
	}
	return doc[0].Value, nil
}
func decodeEJSON(key string, v any) (any, bool, error) {
	var result any
	var err error
	switch key {
	case "$oid":
		var s string
		s, err = ejsonString(v, key)
		if err == nil {
			result, err = bson.ObjectIDFromHex(s)
			if err != nil {
				err = fmt.Errorf("invalid $oid: %w", err)
			}
		}
	case "$numberLong":
		result, err = ejsonInt64(v, key)
	case "$numberInt":
		var n int64
		n, err = ejsonInt64(v, key)
		if err == nil {
			if n < math.MinInt32 || n > math.MaxInt32 {
				err = fmt.Errorf("$numberInt out of range")
			} else {
				result = int32(n)
			}
		}
	case "$numberDecimal":
		var s string
		s, err = ejsonString(v, key)
		if err == nil {
			result, err = bson.ParseDecimal128(s)
			if err != nil {
				err = fmt.Errorf("invalid $numberDecimal: %w", err)
			}
		}
	case "$uuid":
		var s string
		s, err = ejsonString(v, key)
		if err == nil {
			var parsed uuid.UUID
			parsed, err = uuid.Parse(s)
			if err != nil {
				err = fmt.Errorf("invalid $uuid: %w", err)
			} else {
				result = bson.Binary{Subtype: 4, Data: append([]byte(nil), parsed[:]...)}
			}
		}
	case "$date":
		result, err = decodeDate(v)
	case "$regularExpression":
		obj, ok := objectMap(v)
		if !ok {
			err = fmt.Errorf("$regularExpression expects an object")
		} else {
			pattern, _ := obj["pattern"].(string)
			options, _ := obj["options"].(string)
			result = bson.Regex{Pattern: pattern, Options: options}
		}
	case "$binary":
		obj, ok := objectMap(v)
		if !ok {
			err = fmt.Errorf("$binary expects an object")
			break
		}
		s, ok := obj["base64"].(string)
		if !ok {
			err = fmt.Errorf("$binary expects a base64 string")
			break
		}
		subtype := uint64(0)
		if sub, ok := obj["subType"].(string); ok {
			subtype, err = strconv.ParseUint(sub, 16, 8)
			if err != nil {
				err = fmt.Errorf("invalid $binary subType '%s'", sub)
				break
			}
		}
		var data []byte
		data, err = base64.StdEncoding.DecodeString(s)
		if err != nil {
			err = fmt.Errorf("invalid $binary: %w", err)
		} else {
			result = bson.Binary{Subtype: byte(subtype), Data: data}
		}
	case "$timestamp":
		obj, ok := objectMap(v)
		if !ok {
			err = fmt.Errorf("$timestamp expects an object")
			break
		}
		var values [2]uint32
		for i, name := range []string{"t", "i"} {
			n, e := ejsonInt64(obj[name], "$timestamp."+name)
			_, isString := obj[name].(string)
			if e != nil || isString || n < 0 || n > math.MaxUint32 {
				err = fmt.Errorf("$timestamp.%s must be a u32", name)
				break
			}
			values[i] = uint32(n)
		}
		if err == nil {
			result = bson.Timestamp{T: values[0], I: values[1]}
		}
	case "$numberDouble", "$minKey", "$maxKey", "$undefined", "$symbol", "$code", "$dbPointer":
		result, err = nativeEJSON(map[string]any{key: v})
	default:
		return nil, false, nil
	}
	return result, true, err
}
func decodeDate(value any) (any, error) {
	switch v := value.(type) {
	case string:
		parsed, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			parsed, err = time.Parse("2006-01-02", v)
		}
		if err != nil {
			return nil, fmt.Errorf("invalid $date string '%s'", v)
		}
		return bson.DateTime(parsed.UnixMilli()), nil
	case json.Number, int, int32, int64:
		n, err := ejsonInt64(v, "$date millis")
		if err != nil {
			return nil, fmt.Errorf("$date millis must be an integer")
		}
		return bson.DateTime(n), nil
	default:
		if obj, ok := objectMap(v); ok {
			n, e := ejsonInt64(obj["$numberLong"], "$date")
			return bson.DateTime(n), e
		}
		return nil, fmt.Errorf("invalid $date")
	}
}
func bsonToJSONTyped(value any) any {
	switch v := value.(type) {
	case bson.ObjectID:
		return map[string]any{"$oid": v.Hex()}
	case bson.DateTime:
		date := v.Time().UTC()
		if date.Year() < 0 || date.Year() > 9999 {
			return map[string]any{"$date": map[string]any{"$numberLong": strconv.FormatInt(int64(v), 10)}}
		}
		return map[string]any{"$date": date.Format(time.RFC3339Nano)}
	case bson.Decimal128:
		return map[string]any{"$numberDecimal": v.String()}
	case int64:
		if v > 1<<53 || v < -(1<<53) {
			return map[string]any{"$numberLong": strconv.FormatInt(v, 10)}
		}
		return v
	case bson.Timestamp:
		return map[string]any{"$timestamp": map[string]any{"t": v.T, "i": v.I}}
	case bson.Binary:
		if v.Subtype == 4 && len(v.Data) == 16 {
			h := hex.EncodeToString(v.Data)
			return map[string]any{"$uuid": h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]}
		}
		return map[string]any{"$binary": map[string]any{"base64": base64.StdEncoding.EncodeToString(v.Data), "subType": fmt.Sprintf("%02x", v.Subtype)}}
	case bson.D:
		out := orderedjson.New()
		for _, e := range v {
			out.Set(e.Key, bsonToJSONTyped(e.Value))
		}
		return out
	case bson.M:
		out := map[string]any{}
		for k, e := range v {
			out[k] = bsonToJSONTyped(e)
		}
		return out
	case bson.A:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = bsonToJSONTyped(e)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = bsonToJSONTyped(e)
		}
		return out
	case float64:
		if math.IsNaN(v) {
			return map[string]any{"$numberDouble": "NaN"}
		}
		if math.IsInf(v, 1) {
			return map[string]any{"$numberDouble": "Infinity"}
		}
		if math.IsInf(v, -1) {
			return map[string]any{"$numberDouble": "-Infinity"}
		}
		return v
	case bson.Regex:
		return map[string]any{"$regularExpression": map[string]any{"pattern": v.Pattern, "options": v.Options}}
	case bson.MinKey:
		return map[string]any{"$minKey": 1}
	case bson.MaxKey:
		return map[string]any{"$maxKey": 1}
	case bson.Undefined:
		return map[string]any{"$undefined": true}
	case bson.Symbol:
		return map[string]any{"$symbol": string(v)}
	case bson.JavaScript:
		return map[string]any{"$code": string(v)}
	case bson.CodeWithScope:
		return map[string]any{"$code": string(v.Code), "$scope": bsonToJSONTyped(v.Scope)}
	case bson.DBPointer:
		return map[string]any{"$dbPointer": map[string]any{"$ref": v.DB, "$id": map[string]any{"$oid": v.Pointer.Hex()}}}
	default:
		return value
	}
}

func bsonToJSONPlain(value any) any {
	switch v := value.(type) {
	case bson.D:
		out := orderedjson.New()
		for _, e := range v {
			out.Set(e.Key, bsonToJSONPlain(e.Value))
		}
		return out
	case bson.M:
		out := make(map[string]any, len(v))
		for k, e := range v {
			out[k] = bsonToJSONPlain(e)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = bsonToJSONPlain(e)
		}
		return out
	case bson.A:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = bsonToJSONPlain(e)
		}
		return out
	case bson.ObjectID:
		return v.Hex()
	case bson.DateTime:
		return v.Time().UTC().Format(time.RFC3339Nano)
	case bson.Decimal128:
		return v.String()
	case bson.Timestamp:
		return map[string]any{"t": v.T, "i": v.I}
	case bson.Regex:
		return "/" + v.Pattern + "/" + v.Options
	case bson.Symbol:
		return string(v)
	case bson.JavaScript:
		return string(v)
	case bson.CodeWithScope:
		return string(v.Code)
	case bson.Undefined:
		return nil
	case bson.MaxKey:
		return "$maxKey"
	case bson.MinKey:
		return "$minKey"
	case bson.DBPointer:
		return "$dbPointer"
	case bson.Binary:
		if (v.Subtype == 3 || v.Subtype == 4) && len(v.Data) == 16 {
			h := hex.EncodeToString(v.Data)
			return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
		}
		return base64.StdEncoding.EncodeToString(v.Data)
	case float64:
		if math.IsInf(v, 0) || math.IsNaN(v) {
			return nil
		}
		return v
	default:
		return value
	}
}
