package libraryhttp

import (
	"net/http"
	"strings"

	"otto/internal/httpjson"
	"otto/internal/sourceform"
)

func query(w http.ResponseWriter, r *http.Request, key string, required bool) (*string, bool) {
	var out *string
	for _, entry := range strings.Split(r.URL.RawQuery, "&") {
		if entry == "" {
			continue
		}
		k, v, _ := strings.Cut(entry, "=")
		if formDecode(k) != key {
			continue
		}
		if out != nil {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+key+"`")
			return nil, false
		}
		value := formDecode(v)
		out = &value
	}
	if required && out == nil {
		httpjson.Text(w, 400, "Failed to deserialize query string: missing field `"+key+"`")
		return nil, false
	}
	return out, true
}
func formDecode(s string) string { return sourceform.DecodeComponent(s) }
