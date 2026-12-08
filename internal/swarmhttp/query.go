package swarmhttp

import (
	"fmt"
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/rustutf8"
	"strings"
)

func formDecode(s string) string {
	b := make([]byte, 0, len(s))
	hex := func(c byte) (byte, bool) {
		switch {
		case c >= '0' && c <= '9':
			return c - '0', true
		case c >= 'a' && c <= 'f':
			return c - 'a' + 10, true
		case c >= 'A' && c <= 'F':
			return c - 'A' + 10, true
		}
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '+' {
			b = append(b, ' ')
		} else if s[i] == '%' && i+2 < len(s) {
			a, x := hex(s[i+1])
			c, y := hex(s[i+2])
			if x && y {
				b = append(b, a<<4|c)
				i += 2
			} else {
				b = append(b, s[i])
			}
		} else {
			b = append(b, s[i])
		}
	}
	return rustutf8.Lossy(b)
}

func parseQuery(r *http.Request, keys ...string) (map[string]*string, error) {
	allowed := map[string]bool{}
	for _, key := range keys {
		allowed[key] = true
	}
	out := map[string]*string{}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		k = formDecode(k)
		if !allowed[k] {
			continue
		}
		if _, ok := out[k]; ok {
			return nil, fmt.Errorf("duplicate field `%s`", k)
		}
		decoded := formDecode(v)
		// RunsQuery's bool is deserialized at this map entry, before later
		// duplicate fields are visited by Serde's derived struct visitor.
		if k == "lite" && decoded != "true" && decoded != "false" {
			return nil, fmt.Errorf("%s: provided string was not `true` or `false`", k)
		}
		out[k] = &decoded
	}
	return out, nil
}
func queryBool(q map[string]*string, k string, otherwise bool) (bool, error) {
	v := q[k]
	if v == nil {
		return otherwise, nil
	}
	if *v != "true" && *v != "false" {
		return false, fmt.Errorf("%s: provided string was not `true` or `false`", k)
	}
	return *v == "true", nil
}
func failQuery(w http.ResponseWriter, e error) (any, int, error) {
	httpjson.Text(w, 400, "Failed to deserialize query string: "+e.Error())
	return nil, 0, extracted
}
