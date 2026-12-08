package transcript

import (
	"bytes"
	"encoding/json"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

type ParsedUsage struct {
	Model      string `json:"model"`
	Input      uint64 `json:"input"`
	Output     uint64 `json:"output"`
	CacheRead  uint64 `json:"cache_read"`
	CacheWrite uint64 `json:"cache_write"`
}
type CodexMeta struct {
	SessionID *string `json:"session_id"`
	CWD       *string `json:"cwd"`
	Model     *string `json:"model"`
}
type ClaudeLine struct {
	Usage     ParsedUsage `json:"usage"`
	DedupKey  *string     `json:"dedup_key"`
	Timestamp *string     `json:"timestamp"`
	Complete  bool        `json:"complete"`
}

// usageStruct validates unknown fields with the shared IgnoredAny rules while
// retaining raw known fields for the source's lenient field visitors. This
// parser returns presence only, so no late diagnostic ordering is observable.
func usageStruct(raw []byte, fields ...string) (map[string]json.RawMessage, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, false
	}
	known := map[string]bool{}
	for _, f := range fields {
		known[f] = true
	}
	out := map[string]json.RawMessage{}
	if raw[0] == '[' {
		var values []json.RawMessage
		if json.Unmarshal(raw, &values) != nil || len(values) > len(fields) {
			return nil, false
		}
		if !ignoredJSONValid(raw) {
			return nil, false
		}
		for i, v := range values {
			out[fields[i]] = v
		}
		return out, true
	}
	if raw[0] != '{' {
		return nil, false
	}
	if _, err := serdejson.Parse(raw, serdejson.Schema{Name: "TranscriptUsageWire"}); err != nil {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.Token(); err != nil {
		return nil, false
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		key, ok := token.(string)
		if !ok {
			return nil, false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, false
		}
		if known[key] {
			if _, exists := out[key]; exists {
				return nil, false
			}
			out[key] = value
		}
	}
	return out, true
}
func ignoredJSONValid(raw []byte) bool {
	wrapped := make([]byte, 0, len(raw)+6)
	wrapped = append(wrapped, `{"_":`...)
	wrapped = append(wrapped, raw...)
	wrapped = append(wrapped, '}')
	_, err := serdejson.Parse(wrapped, serdejson.Schema{Name: "IgnoredTranscriptValue"})
	return err == nil
}
func lenientString(raw []byte) (*string, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if _, err := serdejson.ParseValue(raw); err != nil {
		return nil, false
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, true
	}
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return &value, true
	}
	return nil, true
}
func lenientCount(raw []byte) (uint64, bool) {
	if len(raw) == 0 {
		return 0, true
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return 0, false
	}
	if raw[0] == '"' {
		if _, err := serdejson.ParseValue(raw); err != nil {
			return 0, false
		}
		return 0, true
	}
	if raw[0] == '-' || raw[0] >= '0' && raw[0] <= '9' {
		n, err := serdejson.NormalizeNumber(string(raw))
		if err != nil {
			return 0, false
		}
		u, _ := strconv.ParseUint(string(n), 10, 64)
		return u, true
	}
	return 0, ignoredJSONValid(raw)
}
func ParseClaudeLine(line string) *ClaudeLine {
	line = strings.TrimSpace(line)
	if line == "" || !strings.Contains(line, `"usage"`) || !strings.Contains(line, `"assistant"`) {
		return nil
	}
	wire, ok := usageStruct([]byte(line), "type", "message", "requestId", "timestamp")
	if !ok {
		return nil
	}
	kind, valid := lenientString(wire["type"])
	if !valid || kind == nil || *kind != "assistant" {
		return nil
	}
	request, valid := lenientString(wire["requestId"])
	if !valid {
		return nil
	}
	ts, valid := lenientString(wire["timestamp"])
	if !valid {
		return nil
	}
	message, ok := usageStruct(wire["message"], "id", "model", "stop_reason", "usage")
	if !ok {
		return nil
	}
	id, valid := lenientString(message["id"])
	if !valid {
		return nil
	}
	model, valid := lenientString(message["model"])
	if !valid {
		return nil
	}
	usage, ok := usageStruct(message["usage"], "input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens")
	if !ok {
		return nil
	}
	counts := make([]uint64, 4)
	for i, key := range []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
		var valid bool
		counts[i], valid = lenientCount(usage[key])
		if !valid {
			return nil
		}
	}
	name := ""
	if model != nil {
		name = *model
	}
	var dedup *string
	if id != nil {
		key := *id + ":"
		if request != nil {
			key += *request
		}
		dedup = &key
	}
	stop := bytes.TrimSpace(message["stop_reason"])
	return &ClaudeLine{Usage: ParsedUsage{Model: name, Input: counts[0], Output: counts[1], CacheRead: counts[2], CacheWrite: counts[3]}, DedupKey: dedup, Timestamp: ts, Complete: len(stop) > 0 && !bytes.Equal(stop, []byte("null"))}
}
func ParseCodexLine(line, fallbackModel string) *ParsedUsage {
	v := ParseLine(strings.TrimSpace(line))
	if text(at(v, "type")) != "event_msg" {
		return nil
	}
	p := at(v, "payload")
	if text(at(p, "type")) != "token_count" {
		return nil
	}
	total := at(at(p, "info"), "total_token_usage")
	if _, ok := total.(map[string]any); !ok {
		return nil
	}
	cache := uintValue(at(total, "cached_input_tokens"))
	return &ParsedUsage{Model: fallbackModel, Input: satSub(uintValue(at(total, "input_tokens")), cache), Output: uintValue(at(total, "output_tokens")), CacheRead: cache}
}
func ParseCodexSessionMeta(line string) *CodexMeta {
	v := ParseLine(strings.TrimSpace(line))
	if text(at(v, "type")) != "session_meta" {
		return nil
	}
	scope := firstPresent(v, "payload")
	if obj, ok := v.(map[string]any); ok {
		if _, exists := obj["payload"]; !exists {
			scope = v
		}
	}
	get := func(key string) any {
		if obj, ok := scope.(map[string]any); ok {
			if value, exists := obj[key]; exists {
				return value
			}
		}
		return at(v, key)
	}
	return &CodexMeta{SessionID: stringValue(get("id")), CWD: stringValue(get("cwd")), Model: ModelName(get("model"))}
}
