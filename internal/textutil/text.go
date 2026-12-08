// Package textutil contains shared Unicode clipping, ANSI stripping and tolerant
// JSON extraction helpers. String inputs correspond to Rust str and must contain
// valid UTF-8; StripANSIBytes accepts arbitrary PTY bytes.
package textutil

import (
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Ellipsis is appended only when clipping cuts the input.
const Ellipsis = "…"

// PrefixChars returns the first max Unicode scalar values without a marker.
// A negative Go budget is treated as zero (Rust budgets are unsigned).
func PrefixChars(s string, max int) string {
	if max < 0 {
		max = 0
	}
	count := 0
	for i := range s {
		if count == max {
			return s[:i]
		}
		count++
	}
	return s
}

// ClipCharsWith appends marker only when s contains more than max scalar values.
func ClipCharsWith(s string, max int, marker string) string {
	head := PrefixChars(s, max)
	if len(head) == len(s) {
		return s
	}
	return head + marker
}

// ClipChars returns at most max scalar values followed by Ellipsis when cut.
func ClipChars(s string, max int) string { return ClipCharsWith(s, max, Ellipsis) }

// ClipBytesOnCharBoundary returns the longest prefix within a byte budget that
// ends at a UTF-8 boundary. The result shares s's underlying storage.
func ClipBytesOnCharBoundary(s string, max int) string {
	if max < 0 {
		max = 0
	}
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

// ClipBytes appends Ellipsis when the byte budget cuts the input. The marker is
// additional to the budget, matching ClipChars.
func ClipBytes(s string, max int) string {
	if max < 0 {
		max = 0
	}
	if len(s) <= max {
		return s
	}
	return ClipBytesOnCharBoundary(s, max) + Ellipsis
}

// visitBalancedObjects emits balanced top-level object spans, ignoring braces
// inside quoted JSON strings. On an unclosed candidate it restarts immediately
// after that candidate's opening brace, allowing a later complete object.
func visitBalancedObjects(text string, visit func(string) bool) {
	i := 0
	for {
		start, depth := -1, 0
		inString, escaped := false, false
		for i < len(text) {
			b := text[i]
			i++
			if inString {
				if escaped {
					escaped = false
				} else if b == '\\' {
					escaped = true
				} else if b == '"' {
					inString = false
				}
				continue
			}
			switch b {
			case '"':
				if start >= 0 {
					inString = true
				}
			case '{':
				if depth == 0 {
					start = i - 1
				}
				depth++
			case '}':
				if depth > 0 {
					depth--
					if depth == 0 {
						if !visit(text[start:i]) {
							return
						}
						// Start a fresh iterator step, resetting the candidate/string state.
						start = -1
					}
				}
			}
		}
		if start < 0 {
			return
		}
		i = start + 1
	}
}

func balancedObjectSpans(text string) []string {
	var spans []string
	visitBalancedObjects(text, func(span string) bool { spans = append(spans, span); return true })
	return spans
}

// FindJSONObject returns the first balanced object span, whether or not it
// parses as JSON. The boolean distinguishes absence from a found span.
func FindJSONObject(text string) (string, bool) {
	var found string
	visitBalancedObjects(text, func(span string) bool { found = span; return false })
	return found, found != ""
}

// ExtractJSON prefers the first lowercase ```json fenced body if it parses,
// then tries balanced object spans in order. Fenced values may be any JSON type.
// Numbers use json.Number so 64-bit integer values are never rounded by Go's
// default float64 decoding. A JSON null is (nil, true), absence is (nil, false).
func ExtractJSON(text string) (any, bool) {
	return ExtractJSONWhere(text, func(any) bool { return true })
}

// ExtractJSONWhere applies accept first to the fence, then each parsed balanced
// span. Rejected preamble objects do not hide a later desired object. The same
// fenced object can be visited again during fallback, just as in Rust.
func ExtractJSONWhere(text string, accept func(any) bool) (any, bool) {
	if fence := strings.Index(text, "```json"); fence >= 0 {
		body := text[fence+len("```json"):]
		if end := strings.Index(body, "```"); end >= 0 {
			if v, ok := parseJSON(strings.TrimSpace(body[:end])); ok && accept(v) {
				return v, true
			}
		}
	}
	var found any
	ok := false
	visitBalancedObjects(text, func(span string) bool {
		if v, valid := parseJSON(span); valid && accept(v) {
			found = v
			ok = true
			return false
		}
		return true
	})
	return found, ok
}

// parseJSON retains serde_json's strict surrogate, finite-number and default
// recursion rules where encoding/json's defaults accept a wider input language.
func parseJSON(text string) (any, bool) {
	if !validJSONStructure(text) {
		return nil, false
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, false
	}
	if !validJSONNumbers(value) {
		return nil, false
	}
	return value, true
}

func validJSONNumbers(value any) bool {
	switch v := value.(type) {
	case json.Number:
		if _, err := strconv.ParseInt(string(v), 10, 64); err == nil {
			return true
		}
		if _, err := strconv.ParseUint(string(v), 10, 64); err == nil {
			return true
		}
		_, err := strconv.ParseFloat(string(v), 64)
		return err == nil
	case []any:
		for _, item := range v {
			if !validJSONNumbers(item) {
				return false
			}
		}
	case map[string]any:
		for _, item := range v {
			if !validJSONNumbers(item) {
				return false
			}
		}
	}
	return true
}

func validJSONStructure(s string) bool {
	depth := 0
	inString := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !inString {
			// Validate each number before map decoding: duplicate keys may
			// discard an earlier overflowing number from the resulting map.
			if b == '-' || (b >= '0' && b <= '9') {
				end := i + 1
				for end < len(s) {
					c := s[end]
					if (c >= '0' && c <= '9') || c == '.' || c == 'e' || c == 'E' || c == '+' || c == '-' {
						end++
						continue
					}
					break
				}
				if !validJSONNumbers(json.Number(s[i:end])) {
					return false
				}
				i = end - 1
				continue
			}
			switch b {
			case '"':
				inString = true
			case '{', '[':
				depth++
				if depth >= 128 {
					return false
				}
			case '}', ']':
				depth--
			}
			continue
		}
		if b == '"' {
			inString = false
			continue
		}
		if b != '\\' {
			continue
		}
		i++
		if i >= len(s) {
			return false
		}
		if s[i] != 'u' {
			continue
		}
		if i+4 >= len(s) {
			return false
		}
		code, err := strconv.ParseUint(s[i+1:i+5], 16, 16)
		if err != nil {
			return false
		}
		i += 4
		if code >= 0xdc00 && code <= 0xdfff {
			return false
		}
		if code >= 0xd800 && code <= 0xdbff {
			if i+6 >= len(s) || s[i+1] != '\\' || s[i+2] != 'u' {
				return false
			}
			low, err := strconv.ParseUint(s[i+3:i+7], 16, 16)
			if err != nil || low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		}
	}
	return true
}

// StripANSI removes CSI, OSC and other two-character ESC sequences. All other
// characters, including CR, LF, TAB and C0 controls, are preserved. In an OSC,
// any ESC ends the sequence; a following backslash is consumed when present.
func StripANSI(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		c, n := utf8.DecodeRuneInString(s[i:])
		i += n
		if c != '\x1b' {
			out.WriteRune(c)
			continue
		}
		if i == len(s) {
			break
		}
		c, n = utf8.DecodeRuneInString(s[i:])
		i += n
		switch c {
		case '[':
			for i < len(s) {
				c, n = utf8.DecodeRuneInString(s[i:])
				i += n
				if c >= 0x40 && c <= 0x7e {
					break
				}
			}
		case ']':
			for i < len(s) {
				c, n = utf8.DecodeRuneInString(s[i:])
				i += n
				if c == '\x07' {
					break
				}
				if c == '\x1b' {
					if i < len(s) && s[i] == '\\' {
						i++
					}
					break
				}
			}
		}
	}
	return out.String()
}

// StripANSIBytes decodes arbitrary PTY bytes with Rust-compatible lossy UTF-8
// grouping before removing escape sequences.
func StripANSIBytes(raw []byte) string {
	var decoded strings.Builder
	decoded.Grow(len(raw))
	for i := 0; i < len(raw); {
		r, n := utf8.DecodeRune(raw[i:])
		if r != utf8.RuneError || n != 1 {
			decoded.WriteRune(r)
			i += n
			continue
		}
		// Rust emits one replacement for a valid but incomplete encoding prefix,
		// and one per invalid leading byte. Go's decoder consumes one byte for both.
		width := 0
		b := raw[i]
		switch {
		case b >= 0xc2 && b <= 0xdf:
			width = 2
		case b >= 0xe0 && b <= 0xef:
			width = 3
		case b >= 0xf0 && b <= 0xf4:
			width = 4
		}
		consumed := 1
		for j := 1; j < width && i+j < len(raw); j++ {
			next := raw[i+j]
			if next < 0x80 || next > 0xbf {
				break
			}
			if j == 1 && ((b == 0xe0 && next < 0xa0) || (b == 0xed && next >= 0xa0) || (b == 0xf0 && next < 0x90) || (b == 0xf4 && next >= 0x90)) {
				break
			}
			consumed++
		}
		decoded.WriteRune(utf8.RuneError)
		i += consumed
	}
	return StripANSI(decoded.String())
}
