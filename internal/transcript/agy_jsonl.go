package transcript

import (
	"bytes"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

func trim(s string) string { return strings.TrimSpace(s) }
func optionalWireString(raw []byte) (*string, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	return nullableString(raw)
}
func ParseAgyTranscriptLine(line string) *ClaudeLine {
	line = strings.TrimSpace(line)
	if line == "" || !strings.Contains(line, `"PLANNER_RESPONSE"`) || !strings.Contains(line, `"token_counts"`) {
		return nil
	}
	wire, ok := usageStruct([]byte(line), "type", "step_index", "status", "created_at", "token_counts")
	if !ok {
		return nil
	}
	kind, valid := optionalWireString(wire["type"])
	if !valid || kind == nil || *kind != "PLANNER_RESPONSE" {
		return nil
	}
	status, valid := optionalWireString(wire["status"])
	if !valid {
		return nil
	}
	timestamp, valid := optionalWireString(wire["created_at"])
	if !valid {
		return nil
	}
	var step *uint64
	if raw := wire["step_index"]; len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		number, err := serdejson.NormalizeNumber(string(raw))
		if err != nil {
			return nil
		}
		value, err := strconv.ParseUint(string(number), 10, 64)
		if err != nil {
			return nil
		}
		step = &value
	}
	counts, ok := usageStruct(wire["token_counts"], "input_tokens", "output_tokens", "thinking_tokens", "cached_read_tokens", "ram_cache_read_tokens")
	if !ok {
		return nil
	}
	values := make([]uint64, 5)
	for i, key := range []string{"input_tokens", "output_tokens", "thinking_tokens", "cached_read_tokens", "ram_cache_read_tokens"} {
		if raw, exists := counts[key]; exists {
			n, err := serdejson.NormalizeNumber(string(raw))
			if err != nil {
				return nil
			}
			values[i], err = strconv.ParseUint(string(n), 10, 64)
			if err != nil {
				return nil
			}
		}
	}
	if values[0]+values[1]+values[2]+values[3]+values[4] == 0 {
		return nil
	}
	var dedup *string
	if step != nil {
		key := "step:" + strconv.FormatUint(*step, 10) + ":"
		if timestamp != nil {
			key += *timestamp
		}
		dedup = &key
	}
	return &ClaudeLine{Usage: ParsedUsage{Model: "gemini-4-argon", Input: values[0], Output: satAdd(values[1], values[2]), CacheRead: values[3] + values[4]}, DedupKey: dedup, Timestamp: timestamp, Complete: status != nil && *status == "DONE"}
}
