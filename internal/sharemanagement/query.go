package sharemanagement

import (
	"errors"
	"net/http"
	"otto/internal/audit"
	"otto/internal/chronotime"
	"otto/internal/httpjson"
	"otto/internal/rustutf8"
	"strconv"
	"strings"
)

// Source form_urlencoded + serde query decoding is ordered and lossy, including
// malformed percent escapes. Do not use URL.Query, which drops those pairs.
func formValue(raw string) string {
	var out strings.Builder
	for i := 0; i < len(raw); i++ {
		switch {
		case raw[i] == '+':
			out.WriteByte(' ')
		case raw[i] == '%' && i+2 < len(raw):
			if v, e := strconv.ParseUint(raw[i+1:i+3], 16, 8); e == nil {
				out.WriteByte(byte(v))
				i += 2
			} else {
				out.WriteByte(raw[i])
			}
		default:
			out.WriteByte(raw[i])
		}
	}
	return rustutf8.Lossy([]byte(out.String()))
}
func auditQuery(w http.ResponseWriter, r *http.Request) (audit.AuditLogQuery, bool) {
	var q audit.AuditLogQuery
	seen := map[string]bool{}
	reject := func(message string) (audit.AuditLogQuery, bool) {
		httpjson.Text(w, 400, "Failed to deserialize query string: "+message)
		return q, false
	}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		key, value, _ := strings.Cut(pair, "=")
		key, value = formValue(key), formValue(value)
		switch key {
		case "from", "to", "action", "user_id", "limit", "offset":
		default:
			continue
		}
		if seen[key] {
			return reject("duplicate field `" + key + "`")
		}
		seen[key] = true
		switch key {
		case "from", "to":
			v, e := chronotime.ParseSerdeDateTime(value)
			if e != nil {
				return reject(key + ": " + e.Error())
			}
			if key == "from" {
				q.From = &v
			} else {
				q.To = &v
			}
		case "action":
			q.Action = &value
		case "user_id":
			q.UserID = &value
		case "limit", "offset":
			v, e := strconv.ParseInt(value, 10, 64)
			if e != nil {
				reason := "invalid digit found in string"
				if value == "" {
					reason = "cannot parse integer from empty string"
				} else if errors.Is(e, strconv.ErrRange) {
					reason = "number too large to fit in target type"
					if strings.HasPrefix(value, "-") {
						reason = "number too small to fit in target type"
					}
				}
				return reject(key + ": " + reason)
			}
			if key == "limit" {
				q.Limit = &v
			} else {
				q.Offset = &v
			}
		}
	}
	return q, true
}
