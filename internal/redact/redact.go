// Package redact ports otto-core's conservative text and JSON redaction pass.
// It reports stable per-kind counts without guessing at token entropy.
package redact

import (
	"otto/internal/orderedjson"
	"sort"
	"strings"
	"unicode"
)

// RedactionHit counts replacements in one class of sensitive data.
type RedactionHit struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

// Redacted contains the cleaned value and an alphabetically sorted hit tally.
type Redacted[T any] struct {
	Value T              `json:"value"`
	Hits  []RedactionHit `json:"hits"`
}

const placeholder = "[redacted]"

type tally map[string]int

func (t tally) hits() []RedactionHit {
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	hits := make([]RedactionHit, 0, len(keys))
	for _, k := range keys {
		hits = append(hits, RedactionHit{Kind: k, Count: t[k]})
	}
	return hits
}

// RedactText preserves whitespace and surrounding punctuation. PEM blocks are
// collapsed before individual words are classified.
func RedactText(input string) Redacted[string] {
	t := make(tally)
	return Redacted[string]{Value: redactTextInto(input, t), Hits: t.hits()}
}

// RedactJSON copies a canonical JSON tree (map[string]any, []any and scalar
// values), replacing sensitive-key values wholesale and scanning other strings.
// Scalar types, including json.Number, pass through without numeric conversion.
func RedactJSON(input any) Redacted[any] {
	t := make(tally)
	return Redacted[any]{Value: redactValue(input, t), Hits: t.hits()}
}

func sensitiveKeyKind(key string) string {
	// Rust str::to_lowercase uses full Unicode casing. U+0130 is the sole
	// unconditional lowercase expansion; Go's simple casing would erase its dot.
	k := strings.ToLower(strings.ReplaceAll(key, "İ", "i\u0307"))
	switch {
	case strings.Contains(k, "password") || strings.Contains(k, "passwd"):
		return "password"
	case strings.Contains(k, "api_key") || strings.Contains(k, "apikey") || strings.Contains(k, "access_key") || strings.Contains(k, "accesskey"):
		return "api_key"
	case strings.Contains(k, "private_key") || strings.Contains(k, "privatekey"):
		return "private_key"
	case strings.Contains(k, "client_secret") || strings.Contains(k, "secret"):
		return "secret"
	case strings.Contains(k, "authorization"):
		return "authorization"
	case strings.Contains(k, "credential"):
		return "credential"
	case strings.Contains(k, "cookie"):
		return "cookie"
	case strings.Contains(k, "token"):
		return "token"
	default:
		return ""
	}
}

func trimPunct(word string) string {
	return strings.Trim(word, "\"'()[],;:<>{}")
}

func asciiAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func isB64URLDotted(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !asciiAlnum(s[i]) && !strings.ContainsRune("-_.+/=", rune(s[i])) {
			return false
		}
	}
	return true
}

func looksLikeEmail(word string) bool {
	at := strings.IndexByte(word, '@')
	if at <= 0 {
		return false
	}
	local, domain := word[:at], word[at+1:]
	if !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return false
	}
	for i := 0; i < len(domain); i++ {
		if !asciiAlnum(domain[i]) && domain[i] != '.' && domain[i] != '-' {
			return false
		}
	}
	for i := 0; i < len(local); i++ {
		if !asciiAlnum(local[i]) && !strings.ContainsRune(".-_+", rune(local[i])) {
			return false
		}
	}
	return true
}

func classifyWord(word string, afterBearer bool) string {
	if strings.HasPrefix(word, "eyJ") && len(word) > 20 && isB64URLDotted(word) {
		return "jwt"
	}
	if len(word) == 20 && strings.HasPrefix(word, "AKIA") {
		valid := true
		for i := 4; i < len(word); i++ {
			c := word[i]
			if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
				valid = false
				break
			}
		}
		if valid {
			return "aws_key"
		}
	}
	if looksLikeEmail(word) {
		return "email"
	}
	if afterBearer && len(word) >= 8 && isB64URLDotted(word) {
		return "bearer"
	}
	return ""
}

func redactTextInto(input string, t tally) string {
	var collapsed strings.Builder
	collapsed.Grow(len(input))
	rest := input
	for {
		start := strings.Index(rest, "-----BEGIN")
		if start < 0 {
			break
		}
		collapsed.WriteString(rest[:start])
		tail := rest[start:]
		end := strings.Index(tail, "-----END")
		if end < 0 {
			collapsed.WriteString(tail)
			rest = ""
			break
		}
		close := len(tail)
		if newline := strings.IndexByte(tail[end:], '\n'); newline >= 0 {
			close = end + newline
		}
		collapsed.WriteString(placeholder)
		t["private_key"]++
		rest = tail[close:]
	}
	collapsed.WriteString(rest)
	s := collapsed.String()
	var out strings.Builder
	out.Grow(len(s))
	afterBearer := false
	flush := func(word string) {
		if word == "" {
			return
		}
		trimmed := trimPunct(word)
		nextAfterBearer := trimmed == "Bearer" || trimmed == "bearer"
		if kind := classifyWord(trimmed, afterBearer); kind != "" {
			start := strings.Index(word, trimmed)
			out.WriteString(word[:start])
			out.WriteString(placeholder)
			out.WriteString(word[start+len(trimmed):])
			t[kind]++
		} else if lhs, rhs, ok := strings.Cut(trimmed, "="); ok {
			val := trimPunct(rhs)
			if val == "Bearer" || val == "bearer" {
				nextAfterBearer = true
			}
			if kind := classifyWord(val, false); kind != "" {
				trimmedStart := strings.Index(word, trimmed)
				rhsOffset := trimmedStart + len(lhs) + 1
				valOffset := rhsOffset + strings.Index(rhs, val)
				out.WriteString(word[:valOffset])
				out.WriteString(placeholder)
				out.WriteString(word[valOffset+len(val):])
				t[kind]++
			} else {
				out.WriteString(word)
			}
		} else {
			out.WriteString(word)
		}
		afterBearer = nextAfterBearer
	}
	wordStart := 0
	for i, ch := range s {
		if unicode.IsSpace(ch) {
			flush(s[wordStart:i])
			out.WriteRune(ch)
			wordStart = i + len(string(ch))
		}
	}
	flush(s[wordStart:])
	return out.String()
}

func redactValue(value any, t tally) any {
	switch v := value.(type) {
	case *orderedjson.Object:
		if v == nil {
			return (*orderedjson.Object)(nil)
		}
		out := orderedjson.New()
		v.Range(func(key string, val any) bool {
			if kind := sensitiveKeyKind(key); kind != "" {
				out.Set(key, placeholder)
				t[kind]++
			} else {
				out.Set(key, redactValue(val, t))
			}
			return true
		})
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, val := range v {
			if kind := sensitiveKeyKind(key); kind != "" {
				out[key] = placeholder
				t[kind]++
			} else {
				out[key] = redactValue(val, t)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, val := range v {
			out[i] = redactValue(val, t)
		}
		return out
	case string:
		return redactTextInto(v, t)
	default:
		return value
	}
}
