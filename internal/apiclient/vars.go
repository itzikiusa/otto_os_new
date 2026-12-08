package apiclient

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
)

func jsonText(v any) string {
	v, _ = normalizeValue(v)
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(v)
	return strings.TrimSuffix(b.String(), "\n")
}
func valueString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return jsonText(v)
}

// Substitute preserves unknown placeholders and expands stored nesting at most
// three passes. User-defined names override Postman dynamic variables.
func Substitute(input string, vars map[string]any) string {
	for pass := 0; pass < 3; pass++ {
		var out strings.Builder
		rest := input
		for {
			start := strings.Index(rest, "{{")
			if start < 0 {
				out.WriteString(rest)
				break
			}
			out.WriteString(rest[:start])
			end := strings.Index(rest[start+2:], "}}")
			if end < 0 {
				out.WriteString(rest[start:])
				break
			}
			end += start + 2
			key := strings.TrimSpace(rest[start+2 : end])
			v, ok := vars[key]
			if ok {
				out.WriteString(valueString(v))
			} else if dynamic, known := dynamicVar(key); known {
				out.WriteString(dynamic)
			} else {
				out.WriteString(rest[start : end+2])
			}
			rest = rest[end+2:]
		}
		next := out.String()
		if next == input || !strings.Contains(next, "{{") {
			return next
		}
		input = next
	}
	return input
}
func dynamicVar(name string) (string, bool) {
	switch name {
	case "$guid", "$randomUUID":
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", false
		}
		b[6] = b[6]&15 | 64
		b[8] = b[8]&63 | 128
		s := hex.EncodeToString(b[:])
		return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:], true
	case "$timestamp":
		return strconv.FormatInt(time.Now().Unix(), 10), true
	case "$isoTimestamp":
		return time.Now().UTC().Format(time.RFC3339Nano), true
	case "$randomInt":
		n, err := rand.Int(rand.Reader, big.NewInt(1000))
		if err != nil {
			return "", false
		}
		return n.String(), true
	}
	return "", false
}
func CheckOverrideVars(vars map[string]any) error {
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if s, ok := vars[k].(string); ok && strings.Contains(s, "{{") {
			return fmt.Errorf("vars override '%s' must not contain '{{' (no nested substitution)", k)
		}
	}
	return nil
}
func MergeStringVars(vars map[string]any, next map[string]string) {
	for k := range vars {
		if _, ok := next[k]; !ok {
			delete(vars, k)
		}
	}
	for k, v := range next {
		vars[k] = v
	}
}
