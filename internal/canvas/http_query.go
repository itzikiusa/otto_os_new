package canvas

import (
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/rustutf8"
	"strings"
)

// form_urlencoded keeps malformed escapes literal and decodes invalid UTF-8
// lossily; net/url.ParseQuery rejects those source-accepted inputs.
func canvasForm(raw string) string {
	hex := func(c byte) int {
		switch {
		case c >= '0' && c <= '9':
			return int(c - '0')
		case c >= 'a' && c <= 'f':
			return int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			return int(c-'A') + 10
		}
		return -1
	}
	b := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '+' {
			b = append(b, ' ')
			continue
		}
		if raw[i] == '%' && i+2 < len(raw) {
			a, c := hex(raw[i+1]), hex(raw[i+2])
			if a >= 0 && c >= 0 {
				b = append(b, byte(a*16+c))
				i += 2
				continue
			}
		}
		b = append(b, raw[i])
	}
	return rustutf8.Lossy(b)
}
func canvasQuery(w http.ResponseWriter, r *http.Request, kind string) (map[string]string, bool) {
	out := map[string]string{}
	// PUT has two independent Query extractors: UpdateSceneQ first, FilesQ
	// second. Preserve their rejection order even if URL entries interleave.
	fields := []string{}
	if kind == "scene" && r.Method == "PUT" {
		fields = append(fields, "summary")
	}
	if kind == "scene" && (r.Method == "GET" || r.Method == "HEAD" || r.Method == "PUT") || kind == "collection" && r.Method == "POST" || kind == "restore" {
		fields = append(fields, "files")
	}
	for _, known := range fields {
		seen := false
		for _, entry := range strings.Split(r.URL.RawQuery, "&") {
			key, val, _ := strings.Cut(entry, "=")
			key = canvasForm(key)
			if key != known {
				continue
			}
			if seen {
				httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+key+"`")
				return nil, false
			}
			seen = true
			val = canvasForm(val)
			if known == "summary" && val != "true" && val != "false" {
				httpjson.Text(w, 400, "Failed to deserialize query string: summary: provided string was not `true` or `false`")
				return nil, false
			}
			out[key] = val
		}
	}
	return out, true
}
