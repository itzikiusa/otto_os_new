package personalagentshttp

import (
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/rustutf8"
	"strconv"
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

type query struct {
	strings  map[string]string
	bools    map[string]bool
	limits   map[string]int64
	unsigned map[string]uint64
}

func (q query) str(k string) *string {
	v, ok := q.strings[k]
	if !ok {
		return nil
	}
	return &v
}
func (q query) boolean(k string) *bool {
	v, ok := q.bools[k]
	if !ok {
		return nil
	}
	return &v
}
func parseQuery(w http.ResponseWriter, r *http.Request, kinds map[string]string) (query, bool) {
	q := query{map[string]string{}, map[string]bool{}, map[string]int64{}, map[string]uint64{}}
	seen := map[string]bool{}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		key, raw, _ := strings.Cut(pair, "=")
		key = formDecode(key)
		kind, known := kinds[key]
		if !known {
			continue
		}
		if seen[key] {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+key+"`")
			return q, false
		}
		seen[key] = true
		v := formDecode(raw)
		switch kind {
		case "string":
			q.strings[key] = v
		case "bool":
			if v != "true" && v != "false" {
				httpjson.Text(w, 400, "Failed to deserialize query string: "+key+": provided string was not `true` or `false`")
				return q, false
			}
			q.bools[key] = v == "true"
		case "i64", "u64":
			var e error
			if kind == "i64" {
				q.limits[key], e = strconv.ParseInt(v, 10, 64)
			} else {
				// Rust u64::from_str accepts one leading '+'. Keep the
				// original spelling for source diagnostics below.
				q.unsigned[key], e = strconv.ParseUint(strings.TrimPrefix(v, "+"), 10, 64)
			}
			if e != nil {
				message := "invalid digit found in string"
				if v == "" {
					message = "cannot parse integer from empty string"
				} else if strings.Contains(e.Error(), "value out of range") {
					message = "number too large to fit in target type"
					if kind == "i64" && strings.HasPrefix(v, "-") {
						message = "number too small to fit in target type"
					}
				}
				httpjson.Text(w, 400, "Failed to deserialize query string: "+key+": "+message)
				return q, false
			}
		}
	}
	return q, true
}
