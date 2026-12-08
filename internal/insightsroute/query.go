package insightsroute

import (
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/sourceform"
	"strconv"
	"strings"
)

func Query(w http.ResponseWriter, r *http.Request, fields map[string]string) (map[string]any, bool) {
	out := map[string]any{}
	reject := func(message string) (map[string]any, bool) {
		httpjson.Text(w, 400, "Failed to deserialize query string: "+message)
		return nil, false
	}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		key, value, _ := strings.Cut(pair, "=")
		key = sourceform.DecodeComponent(key)
		value = sourceform.DecodeComponent(value)
		kind, known := fields[key]
		if !known {
			continue
		}
		if _, seen := out[key]; seen {
			return reject("duplicate field `" + key + "`")
		}
		switch kind {
		case "uint":
			text := value
			if strings.HasPrefix(text, "+") {
				text = text[1:]
			}
			n, e := strconv.ParseUint(text, 10, 64)
			if e != nil {
				message := "invalid digit found in string"
				if value == "" {
					message = "cannot parse integer from empty string"
				} else if strings.Contains(e.Error(), "value out of range") {
					message = "number too large to fit in target type"
				}
				return reject(key + ": " + message)
			}
			out[key] = n
		case "bool":
			if value != "true" && value != "false" {
				return reject(key + ": provided string was not `true` or `false`")
			}
			out[key] = value == "true"
		default:
			out[key] = value
		}
	}
	for key, kind := range fields {
		if kind == "required" {
			if _, ok := out[key]; !ok {
				return reject("missing field `" + key + "`")
			}
		}
	}
	return out, true
}

func ReportListQuery(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	return Query(w, r, map[string]string{"offset": "uint", "limit": "uint", "summaries": "bool", "latest": "bool"})
}

func LatestReportPreview(values map[string]any) bool {
	return values["latest"] == true && values["summaries"] == true && values["offset"] == nil && values["limit"] == nil
}
