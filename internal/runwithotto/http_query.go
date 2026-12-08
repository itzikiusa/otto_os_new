package runwithotto

import (
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/rustutf8"
	"strconv"
	"strings"
)

// serde_urlencoded processes ordered pairs, ignores unknown keys and rejects a
// repeated known scalar. Invalid percent escapes survive; UTF8 is lossy.
func runForm(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '+' {
			b.WriteByte(' ')
		} else if raw[i] == '%' && i+2 < len(raw) {
			v, e := strconv.ParseUint(raw[i+1:i+3], 16, 8)
			if e == nil {
				b.WriteByte(byte(v))
				i += 2
			} else {
				b.WriteByte(raw[i])
			}
		} else {
			b.WriteByte(raw[i])
		}
	}
	return rustutf8.Lossy([]byte(b.String()))
}
func runDetectQuery(w http.ResponseWriter, req *http.Request) (string, bool) {
	value := ""
	seen := false
	for _, pair := range strings.Split(req.URL.RawQuery, "&") {
		key, raw, _ := strings.Cut(pair, "=")
		if runForm(key) != "q" {
			continue
		}
		if seen {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `q`")
			return "", false
		}
		seen = true
		value = runForm(raw)
	}
	if !seen {
		httpjson.Text(w, 400, "Failed to deserialize query string: missing field `q`")
		return "", false
	}
	return value, true
}
