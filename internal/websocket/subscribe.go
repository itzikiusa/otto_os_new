package websocket

import (
	"encoding/json"
	"fmt"
	"otto/internal/serdejson"
	"sort"
	"strconv"
	"unicode/utf8"
)

var subscribeSchema = serdejson.Schema{Name: "Subscribe", Fields: []serdejson.Field{
	{Name: "type", Kind: serdejson.String, Required: true},
	{Name: "topics", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}},
}}

// parseSubscribe distinguishes invalid frames (false) from a cleared filter
// (nil,true). The shared parser retains both Serde struct representations and
// iterative IgnoredAny skips, including accepted deeply nested unknown fields.
func parseSubscribe(text string) (map[string]bool, bool) {
	fields, e := serdejson.Parse([]byte(text), subscribeSchema)
	if e != nil {
		return nil, false
	}
	var kind string
	var topics []string
	if json.Unmarshal(fields["type"], &kind) != nil || kind != "subscribe" || json.Unmarshal(fields["topics"], &topics) != nil || len(topics) > 64 {
		return nil, false
	}
	var out map[string]bool
	if len(topics) > 0 {
		out = make(map[string]bool, len(topics))
	}
	for _, topic := range topics {
		if len(topic) == 0 || len(topic) > 64 {
			return nil, false
		}
		out[topic] = true
	}
	return out, true
}
func subscribeAck(filter map[string]bool, bootID string) string {
	var topics []string
	if filter != nil {
		topics = make([]string, 0, len(filter))
		for t := range filter {
			topics = append(topics, t)
		}
		sort.Strings(topics)
	}
	raw, _ := json.Marshal(struct {
		Type   string   `json:"type"`
		Topics []string `json:"topics"`
		BootID string   `json:"boot_id"`
	}{"subscribe_ack", topics, bootID})
	return string(raw)
}

// sourceString validates only fields deserialized as Rust String. IgnoredAny
// values deliberately retain Serde's less restrictive skipped-string grammar.
func sourceString(raw []byte) (string, error) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' || !utf8.Valid(raw) {
		return "", fmt.Errorf("invalid String")
	}
	for i := 1; i < len(raw)-1; i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if i >= len(raw)-1 {
			return "", fmt.Errorf("invalid escape")
		}
		if raw[i] != 'u' {
			continue
		}
		if i+4 >= len(raw) {
			return "", fmt.Errorf("invalid Unicode escape")
		}
		n, e := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if e != nil {
			return "", e
		}
		i += 4
		if n >= 0xdc00 && n <= 0xdfff {
			return "", fmt.Errorf("lone trailing surrogate")
		}
		if n >= 0xd800 && n <= 0xdbff {
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return "", fmt.Errorf("lone leading surrogate")
			}
			low, e := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
			if e != nil || low < 0xdc00 || low > 0xdfff {
				return "", fmt.Errorf("invalid surrogate pair")
			}
			i += 6
		}
	}
	var out string
	e := json.Unmarshal(raw, &out)
	return out, e
}
