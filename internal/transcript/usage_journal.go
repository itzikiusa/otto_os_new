package transcript

import (
	"bytes"
	"encoding/json"
	"otto/internal/serdejson"
	"strconv"
)

func (f *ResponseFolder) MarshalJSON() ([]byte, error) {
	recent := map[string][2]any{}
	for key, value := range f.recent {
		recent[key] = [2]any{value.usage, value.timestamp}
	}
	order := append([]string{}, f.order...)
	return json.Marshal(struct {
		Cap    int               `json:"cap"`
		Recent map[string][2]any `json:"recent"`
		Order  []string          `json:"order"`
	}{f.cap, recent, order})
}
func (f *ResponseFolder) UnmarshalJSON(raw []byte) error {
	wire, ok := usageStruct(raw, "cap", "recent", "order")
	if !ok {
		return errUsageCheckpoint
	}
	number, err := serdejson.NormalizeNumber(string(wire["cap"]))
	if err != nil {
		return errUsageCheckpoint
	}
	capacity, err := strconv.ParseUint(string(number), 10, 64)
	if err != nil || capacity > uint64(^uint(0)>>1) {
		return errUsageCheckpoint
	}
	recent := map[string]countedResponse{}
	if !eachRawMap(wire["recent"], func(key string, raw json.RawMessage) bool {
		var tuple []json.RawMessage
		if json.Unmarshal(raw, &tuple) != nil || len(tuple) != 2 {
			return false
		}
		usage, ok := strictParsedUsage(tuple[0])
		if !ok {
			return false
		}
		ts, ok := nullableString(tuple[1])
		if !ok {
			return false
		}
		recent[key] = countedResponse{usage: usage, timestamp: ts}
		return true
	}) {
		return errUsageCheckpoint
	}
	value, err := decodeSourceValue(wire["order"])
	if err != nil {
		return errUsageCheckpoint
	}
	order, ok := stringArray(value)
	if !ok {
		return errUsageCheckpoint
	}
	f.cap = int(capacity)
	f.recent = recent
	f.order = order
	return nil
}
func strictParsedUsage(raw []byte) (ParsedUsage, bool) {
	wire, ok := usageStruct(raw, "model", "input", "output", "cache_read", "cache_write")
	if !ok {
		return ParsedUsage{}, false
	}
	model := bytes.TrimSpace(wire["model"])
	if len(model) == 0 || model[0] != '"' {
		return ParsedUsage{}, false
	}
	value, err := decodeSourceValue(model)
	if err != nil {
		return ParsedUsage{}, false
	}
	name, ok := value.(string)
	if !ok {
		return ParsedUsage{}, false
	}
	counts := make([]uint64, 4)
	for i, key := range []string{"input", "output", "cache_read", "cache_write"} {
		n, err := serdejson.NormalizeNumber(string(wire[key]))
		if err != nil {
			return ParsedUsage{}, false
		}
		counts[i], err = strconv.ParseUint(string(n), 10, 64)
		if err != nil {
			return ParsedUsage{}, false
		}
	}
	return ParsedUsage{Model: name, Input: counts[0], Output: counts[1], CacheRead: counts[2], CacheWrite: counts[3]}, true
}
func nullableString(raw []byte) (*string, bool) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, true
	}
	value, err := decodeSourceValue(raw)
	if err != nil {
		return nil, false
	}
	s, ok := value.(string)
	if !ok {
		return nil, false
	}
	return &s, true
}
