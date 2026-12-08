package apiclient

import (
	"encoding/json"
	"fmt"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

// requestToExecute is the source request_to_execute clone. Variables belong to
// the runner's chained map, so environment and execution overrides start unset.
func requestToExecute(saved Request) ExecuteRequest {
	order := cloneRequestValueOrder(saved.Headers, saved.Query, saved.Auth, saved.valueOrder)
	var headers, query, auth any
	order.assign(&headers, &query, &auth)
	var ssh *string
	if saved.SSHConnectionID != nil {
		value := *saved.SSHConnectionID
		ssh = &value
	}
	return ExecuteRequest{valueOrder: order, Method: saved.Method, URL: saved.URL, Headers: headers, Query: query,
		BodyMode: saved.BodyMode, Body: saved.Body, Auth: auth, SSHConnectionID: ssh}
}

func applyExtrasSettings(extras any, exec *ExecuteRequest) {
	object, _ := extras.(map[string]any)
	settings, _ := object["settings"].(map[string]any)
	// A serde_json floating number is not as_u64 even when mathematically whole.
	if value, ok := sourceUnsigned(settings["timeout_ms"]); ok {
		exec.TimeoutMS = &value
	}
	if value, ok := settings["follow_redirects"].(bool); ok {
		exec.FollowRedirects = &value
	}
	if value, ok := settings["tls_verify"].(bool); ok {
		exec.VerifySSL = &value
	}
}

func sourceUnsigned(value any) (uint64, bool) {
	switch v := value.(type) {
	case json.Number:
		n, err := strconv.ParseUint(string(v), 10, 64)
		return n, err == nil
	case uint64:
		return v, true
	case uint:
		return uint64(v), true
	case int:
		return uint64(v), v >= 0
	case int64:
		return uint64(v), v >= 0
	}
	return 0, false
}

// Parse with the shared serde Value parser before decoding, preserving source
// malformed-JSON diagnostics, recursion limits and null/number semantics.
func parseGraphQLVariables(extras any) (map[string]any, error) {
	object, _ := extras.(map[string]any)
	text, _ := object["graphql_variables"].(string)
	if strings.TrimSpace(text) == "" {
		return map[string]any{}, nil
	}
	raw, err := serdejson.ParseValue([]byte(text))
	if err != nil {
		message := err.Error()
		if source, ok := err.(*serdejson.Error); ok {
			message = source.Plain()
		}
		return nil, fmt.Errorf("GraphQL variables must be a valid JSON object: %s", message)
	}
	value := decodeValue(string(raw))
	vars, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("GraphQL variables must be a JSON object")
	}
	return vars, nil
}
