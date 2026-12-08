package dbviewer

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"

	"otto/internal/connectionsrepo"
	"otto/internal/core"
)

func requireCompatibleCredential(logical, profile connectionsrepo.Connection) error {
	if logical.Kind != profile.Kind {
		return credentialMismatch()
	}
	a, e := credentialEndpointParams(logical.Params)
	if e != nil {
		return e
	}
	b, e := credentialEndpointParams(profile.Params)
	if e != nil {
		return e
	}
	if !reflect.DeepEqual(a, b) {
		return credentialMismatch()
	}
	return nil
}
func credentialMismatch() error {
	return nativeScopeError("credential profile must match the logical engine, endpoint, database, TLS and SSH configuration")
}
func credentialEndpointParams(raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var v any
	if e := decoder.Decode(&v); e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "bad json column: " + e.Error()}
	}
	if object, ok := v.(map[string]any); ok {
		for _, k := range []string{"user", "username", "password"} {
			delete(object, k)
		}
	}
	return numericJSONValue(v), nil
}

// serde_json compares parsed numeric values, not their source spelling. Preserve
// integer precision and the integer/float distinction instead of float64-only
// decoding (which collapses adjacent values above 2^53).
func numericJSONValue(v any) any {
	switch x := v.(type) {
	case json.Number:
		if n, e := x.Int64(); e == nil {
			return n
		}
		if n, e := strconv.ParseUint(string(x), 10, 64); e == nil {
			return n
		}
		if n, e := x.Float64(); e == nil {
			return n
		}
		return x
	case map[string]any:
		for k, value := range x {
			x[k] = numericJSONValue(value)
		}
	case []any:
		for i, value := range x {
			x[i] = numericJSONValue(value)
		}
	}
	return v
}
