package outward

import (
	"encoding/json"
	"net/url"
	"strings"

	"otto/internal/apiclient"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/redact"
)

// Normalize data, never execute cURL. Approval hashing sees the complete raw
// semantic intent; audit/preview redaction is a separate copy made afterwards.
func NormalizeAPIUpsertIntent(arguments any) (any, error) {
	raw, err := orderedjson.Marshal(arguments)
	if err != nil {
		return nil, err
	}
	decoded, err := orderedjson.Decode(raw)
	if err != nil {
		return nil, err
	}
	args, ok := decoded.(*orderedjson.Object)
	if !ok {
		return arguments, nil
	}
	value, present := args.Get("curl")
	if !present {
		return args, nil
	}
	curl, ok := value.(string)
	if !ok {
		return nil, core.Error{Kind: core.Invalid, Detail: "argument 'curl' must be a string"}
	}
	args.Remove("curl")
	if curl == "" {
		return args, nil
	}
	parsed, err := apiclient.ParseCurl(curl)
	if err != nil {
		return nil, core.Error{Kind: core.Invalid, Detail: err.Error()}
	}
	fields := []orderedjson.Entry{{Key: "method", Value: parsed.Method}, {Key: "url", Value: parsed.URL}, {Key: "headers", Value: parsed.Headers}, {Key: "query", Value: parsed.Query}, {Key: "body_mode", Value: parsed.BodyMode}, {Key: "body", Value: parsed.Body}, {Key: "auth", Value: parsed.Auth}}
	for _, entry := range fields {
		if _, present := args.Get(entry.Key); !present {
			args.Set(entry.Key, entry.Value)
		}
	}
	return args, nil
}

func RedactAPIUpsertIntent(value any) any {
	// Reuse the API client's auth/header/query masks rather than inventing a
	// different list of secret header names for MCP. Work on JSON copies only.
	raw, _ := orderedjson.Marshal(value)
	var args map[string]any
	if json.Unmarshal(raw, &args) != nil {
		return redact.RedactJSON(value).Value
	}
	shape := apiclient.ShapeRequestAgent(apiclient.Request{Auth: args["auth"], Headers: args["headers"], Query: args["query"]})
	if _, present := args["auth"]; present {
		args["auth"] = shape.Auth
	}
	if _, present := args["headers"]; present {
		args["headers"] = shape.Headers
	}
	if _, present := args["query"]; present {
		args["query"] = shape.Query
	}
	if body, ok := args["body"].(string); ok && body != "" {
		var decoded any
		if json.Unmarshal([]byte(body), &decoded) == nil {
			if rows, ok := decoded.([]any); ok {
				decoded = apiclient.ShapeRequestAgent(apiclient.Request{Headers: rows}).Headers
			}
			masked := redact.RedactJSON(decoded).Value
			encoded, _ := json.Marshal(masked)
			args["body"] = string(encoded)
		} else if args["body_mode"] == "form" {
			if form, err := url.ParseQuery(body); err == nil {
				args["body"] = redactedAPIQuery(form)
			} else {
				args["body"] = apiclient.SecretMask
			}
		} else {
			args["body"] = apiclient.SecretMask
		}
	}
	if address, ok := args["url"].(string); ok {
		if parsed, err := url.Parse(address); err == nil {
			if parsed.User != nil {
				if _, has := parsed.User.Password(); has {
					parsed.User = url.UserPassword(parsed.User.Username(), apiclient.SecretMask)
				}
			}
			if parsed.RawQuery != "" {
				parsed.RawQuery = redactedAPIQuery(parsed.Query())
			}
			args["url"] = parsed.String()
		}
	}
	// Raw curl is not kept after normalization; protect early-error callers too.
	if _, present := args["curl"]; present {
		args["curl"] = apiclient.SecretMask
	}
	return redact.RedactJSON(args).Value
}
func redactedAPIQuery(values url.Values) string {
	input := map[string]any{}
	for key, value := range values {
		input[key] = value
	}
	masked, _ := apiclient.MaskVariables(input).(map[string]any)
	output := url.Values{}
	for key, value := range masked {
		switch item := value.(type) {
		case string:
			output.Set(key, item)
		case []string:
			output[key] = item
		}
	}
	return strings.ReplaceAll(output.Encode(), "%2A%2A%2A", "***")
}
