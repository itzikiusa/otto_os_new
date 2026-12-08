package apiclient

import (
	"encoding/base64"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

func jwtTokenByte(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.'
}
func jwtParts(token string) ([]string, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || !strings.HasPrefix(parts[0], "eyJ") {
		return nil, false
	}
	for _, part := range parts {
		if part == "" {
			return nil, false
		}
		for _, r := range part {
			if !jwtTokenByte(r) || r == '.' {
				return nil, false
			}
		}
	}
	return parts, true
}
func safeJWTClaims(token string) map[string]any {
	parts, ok := jwtParts(token)
	if !ok {
		return nil
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
	if err != nil {
		raw, err = base64.StdEncoding.Strict().DecodeString(parts[1])
	}
	if err != nil {
		return nil
	}
	if _, err = serdejson.ParseValue(raw); err != nil {
		return nil
	}
	object, ok := decodeValue(string(raw)).(map[string]any)
	if !ok {
		return nil
	}
	safe := map[string]any{}
	for _, key := range []string{"exp", "iat", "nbf", "iss", "aud", "scope"} {
		if value, present := object[key]; present {
			safe[key] = value
		}
	}
	if exp, ok := object["exp"].(json.Number); ok {
		if seconds, err := strconv.ParseInt(string(exp), 10, 64); err == nil {
			if date, err := chronotime.FromUnix(seconds, 0); err == nil {
				safe["exp_iso"] = date.RFC3339()
			}
			safe["expires_in_s"] = seconds - chronotime.Now().Unix()
		}
	}
	return safe
}

// The full source app enables serde_json/preserve_order via otto-design. Walk
// raw JSON in insertion order, retaining first key position/last duplicate value.
func jwtClaims(body string) map[string]any {
	found := map[string]any{}
	var walk func(any, string)
	walk = func(value any, path string) {
		if len(found) >= 8 {
			return
		}
		switch v := value.(type) {
		case string:
			if safe := safeJWTClaims(v); safe != nil {
				found[path] = safe
			}
		case []any:
			for i, item := range v {
				walk(item, path+"/"+strconv.Itoa(i))
				if len(found) >= 8 {
					break
				}
			}
		case *orderedjson.Object:
			v.Range(func(key string, item any) bool {
				walk(item, path+"/"+strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1"))
				return len(found) < 8
			})
		}
	}
	if value, err := orderedjson.Decode([]byte(body)); err == nil {
		walk(value, "")
	} else {
		number := 0
		for _, token := range strings.FieldsFunc(body, func(r rune) bool { return !jwtTokenByte(r) }) {
			if safe := safeJWTClaims(token); safe != nil {
				number++
				found["text#"+strconv.Itoa(number)] = safe
				if number == 8 {
					break
				}
			}
		}
	}
	if len(found) == 0 {
		return nil
	}
	return found
}

func maskJWTs(input string) string {
	var out strings.Builder
	rest := input
	for {
		before, tail, ok := strings.Cut(rest, "eyJ")
		if !ok {
			break
		}
		out.WriteString(before)
		tail = "eyJ" + tail
		end := strings.IndexFunc(tail, func(r rune) bool { return !jwtTokenByte(r) })
		if end < 0 {
			end = len(tail)
		}
		candidate := tail[:end]
		if _, ok := jwtParts(candidate); ok {
			out.WriteString(SecretMask)
		} else {
			out.WriteString(candidate)
		}
		rest = tail[end:]
	}
	out.WriteString(rest)
	return out.String()
}
