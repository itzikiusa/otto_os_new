package proofhttp

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"otto/internal/httpjson"
	"otto/internal/rustutf8"
)

type queryKind uint8

const (
	queryString queryKind = iota
	queryU32
	queryBool
)

// Decode in wire order, as serde_urlencoded + serde_path_to_error do: a bad
// first value precedes a later duplicate; unknown fields are ignored entirely.
func sourceQuery(w http.ResponseWriter, r *http.Request, schema map[string]queryKind) (url.Values, bool) {
	out := url.Values{}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		key, value, _ := strings.Cut(pair, "=")
		key, value = decodeForm(key), decodeForm(value)
		kind, known := schema[key]
		if !known {
			continue
		}
		failure := ""
		if out.Has(key) {
			failure = "duplicate field `" + key + "`"
		} else {
			switch kind {
			case queryBool:
				if value != "true" && value != "false" {
					failure = key + ": provided string was not `true` or `false`"
				}
			case queryU32:
				text := strings.TrimPrefix(value, "+")
				_, err := strconv.ParseUint(text, 10, 32)
				if err != nil {
					reason := "invalid digit found in string"
					if text == "" {
						reason = "cannot parse integer from empty string"
					} else if errors.Is(err, strconv.ErrRange) {
						reason = "number too large to fit in target type"
					}
					failure = key + ": " + reason
				}
			}
		}
		if failure != "" {
			httpjson.Text(w, 400, "Failed to deserialize query string: "+failure)
			return nil, false
		}
		out.Set(key, value)
	}
	return out, true
}

// form_urlencoded preserves malformed escapes and replaces ill-formed UTF-8.
func decodeForm(raw string) string {
	var out strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '+' {
			out.WriteByte(' ')
		} else if raw[i] == '%' && i+2 < len(raw) {
			v, err := strconv.ParseUint(raw[i+1:i+3], 16, 8)
			if err == nil {
				out.WriteByte(byte(v))
				i += 2
			} else {
				out.WriteByte(raw[i])
			}
		} else {
			out.WriteByte(raw[i])
		}
	}
	return rustutf8.Lossy([]byte(out.String()))
}
