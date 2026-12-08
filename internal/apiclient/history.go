package apiclient

import (
	"strings"
	"unicode/utf8"
)

func truncateUTF8(s string, cap int) (string, bool) {
	if len(s) <= cap {
		return s, false
	}
	for cap > 0 && !utf8.RuneStart(s[cap]) {
		cap--
	}
	return s[:cap], true
}
func capHistoryRequest(request map[string]any) {
	cut := false
	if body, ok := request["body"].(string); ok {
		mode := stringField(request, "body_mode", "")
		if (mode == "multipart" || mode == "form-data" || mode == "formdata") && strings.HasPrefix(strings.TrimSpace(body), "[") {
			if fields, ok := decodeValue(body).([]any); ok {
				changed := false
				for _, v := range fields {
					field, ok := v.(map[string]any)
					if !ok || stringField(field, "type", "") != "file" {
						continue
					}
					if encoded, ok := field["value"].(string); ok {
						encoded = strings.TrimSpace(encoded)
						padding := min(len(encoded)-len(strings.TrimRight(encoded, "=")), 2)
						size := max(len(encoded)/4*3-padding, 0)
						field["value"] = ""
						field["size"] = size
						field["missing_content"] = true
						changed = true
						cut = true
					}
				}
				if changed {
					body = jsonText(fields)
				}
			}
		}
		var truncated bool
		body, truncated = truncateUTF8(body, 64*1024)
		cut = cut || truncated
		request["body"] = body
	}
	if cut {
		request["request_truncated"] = true
	}
}
func historyResponse(response Response, values []string) Response {
	copy := response
	copy.Headers = decodeValue(jsonText(response.Headers))
	copy.Trace = append([]TraceStep{}, response.Trace...)
	copy.BodyBase64 = ""
	copy.BodyID = nil
	scrubResponse(&copy, values)
	var cut bool
	copy.Body, cut = truncateUTF8(copy.Body, 64*1024)
	if cut {
		copy.Truncated = true
	}
	return copy
}
