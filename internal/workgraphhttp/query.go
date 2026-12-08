package workgraphhttp

import (
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/workgraph"
	"strconv"
	"strings"
)

func parseQuery(w http.ResponseWriter, r *http.Request) (workgraph.MissionFilter, bool) {
	f := workgraph.MissionFilter{}
	seen := map[string]bool{}
	for _, entry := range strings.Split(r.URL.RawQuery, "&") {
		if entry == "" {
			continue
		}
		k, v, _ := strings.Cut(entry, "=")
		k, v = formDecode(k), formDecode(v)
		switch k {
		case "kind", "status", "risk", "q", "limit":
		default:
			continue
		}
		if seen[k] {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+k+"`")
			return f, false
		}
		seen[k] = true
		switch k {
		case "kind":
			if value, ok := workgraph.ParseWorkKind(v); ok {
				f.Kind = &value
			}
		case "status":
			if value, ok := workgraph.ParseWorkStatus(v); ok {
				f.Status = &value
			}
		case "risk":
			if value, ok := workgraph.ParseRiskLevel(v); ok {
				f.Risk = &value
			}
		case "q":
			if strings.TrimSpace(v) != "" {
				f.Q = &v
			}
		case "limit":
			value, e := strconv.ParseInt(v, 10, 64)
			if e != nil {
				message := "invalid digit found in string"
				if v == "" {
					message = "cannot parse integer from empty string"
				} else if strings.Contains(e.Error(), "value out of range") {
					message = "number too large to fit in target type"
					if strings.HasPrefix(v, "-") {
						message = "number too small to fit in target type"
					}
				}
				httpjson.Text(w, 400, "Failed to deserialize query string: limit: "+message)
				return f, false
			}
			f.Limit = &value
		}
	}
	return f, true
}
