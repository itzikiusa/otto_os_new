package gitservice

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"otto/internal/core"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

func decodeProviderValue(raw json.RawMessage) (any, error) {
	if _, err := serdejson.ParseValue(raw); err != nil {
		return nil, err
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return normalizeProviderJSON(value), nil
}
func (p *ProviderHTTP) readValue(resp *http.Response) (any, error) {
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: p.provider + ": bad json: " + err.Error()}
	}
	value, err := decodeProviderValue(raw)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: p.provider + ": bad json: " + err.Error()}
	}
	return value, nil
}
func valueAt(value any, path ...string) any {
	for _, key := range path {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[key]
	}
	return value
}
func valueString(value any, path ...string) string {
	result, _ := valueAt(value, path...).(string)
	return result
}
func valueStringOption(value any, path ...string) *string {
	result, ok := valueAt(value, path...).(string)
	if !ok || result == "" {
		return nil
	}
	return &result
}
func valueUintOption(value any, path ...string) *uint64 {
	number, ok := valueAt(value, path...).(json.Number)
	if !ok {
		return nil
	}
	result, err := strconv.ParseUint(string(number), 10, 64)
	if err != nil {
		return nil
	}
	return &result
}
func valueUint(value any, path ...string) uint64 {
	result := valueUintOption(value, path...)
	if result == nil {
		return 0
	}
	return *result
}
func valueBool(value any, path ...string) *bool {
	result, ok := valueAt(value, path...).(bool)
	if !ok {
		return nil
	}
	return &result
}
func valueArray(value any, path ...string) []any {
	result, _ := valueAt(value, path...).([]any)
	return providerSlice(result)
}
func valueRawRows(rows []json.RawMessage) ([]any, error) {
	result := make([]any, 0, len(rows))
	for _, raw := range rows {
		value, err := decodeProviderValue(raw)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, nil
}
func percentEncode(value string) string {
	var out strings.Builder
	const digits = "0123456789ABCDEF"
	for _, c := range []byte(value) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_.~", rune(c)) {
			out.WriteByte(c)
		} else {
			out.WriteByte('%')
			out.WriteByte(digits[c>>4])
			out.WriteByte(digits[c&15])
		}
	}
	return out.String()
}
func encodeRefPath(name string) string {
	parts := strings.Split(name, "/")
	for i, part := range parts {
		parts[i] = percentEncode(part)
	}
	return strings.Join(parts, "/")
}
func asciiLower(value string) string {
	raw := []byte(value)
	for i, c := range raw {
		if c >= 'A' && c <= 'Z' {
			raw[i] = c + ('a' - 'A')
		}
	}
	return string(raw)
}
func reviewerWarning(names []string, err error) string {
	return fmt.Sprintf("could not request reviewer(s) %s: %v", strings.Join(names, ", "), err)
}
func providerScopes(headers http.Header) []string {
	scopes := []string{}
	for _, part := range strings.Split(headers.Get("X-OAuth-Scopes"), ",") {
		if scope := strings.TrimSpace(part); scope != "" {
			scopes = append(scopes, scope)
		}
	}
	return scopes
}
