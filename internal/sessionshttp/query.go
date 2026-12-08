package sessionshttp

import (
	"net/http"
	"strconv"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/sessionsrepo"
)

type listQuery struct {
	archived, foreground                           *bool
	kind, source, status, before, withSources, ids *string
	limit                                          *uint32
}

func queryError(w http.ResponseWriter, field, msg string) {
	httpjson.Text(w, 400, "Failed to deserialize query string: "+field+": "+msg)
}
func parseListQuery(w http.ResponseWriter, r *http.Request) (listQuery, bool) {
	q := listQuery{}
	seen := map[string]bool{}
	for _, entry := range strings.Split(r.URL.RawQuery, "&") {
		if entry == "" {
			continue
		}
		k, v, _ := strings.Cut(entry, "=")
		k, v = formDecode(k), formDecode(v)
		known := true
		switch k {
		case "archived", "foreground", "kind", "source", "status", "before", "with_sources", "ids", "limit":
		default:
			known = false
		}
		if !known {
			continue
		}
		if seen[k] {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+k+"`")
			return q, false
		}
		seen[k] = true
		switch k {
		case "archived", "foreground":
			if v != "true" && v != "false" {
				queryError(w, k, "provided string was not `true` or `false`")
				return q, false
			}
			b := v == "true"
			if k == "archived" {
				q.archived = &b
			} else {
				q.foreground = &b
			}
		case "limit":
			n, e := strconv.ParseUint(strings.TrimPrefix(v, "+"), 10, 32)
			if e != nil || v == "" {
				msg := "invalid digit found in string"
				if v == "" {
					msg = "cannot parse integer from empty string"
				} else if e != nil && strings.Contains(e.Error(), "value out of range") {
					msg = "number too large to fit in target type"
				}
				queryError(w, k, msg)
				return q, false
			}
			u := uint32(n)
			q.limit = &u
		case "kind":
			q.kind = &v
		case "source":
			q.source = &v
		case "status":
			q.status = &v
		case "before":
			q.before = &v
		case "with_sources":
			q.withSources = &v
		case "ids":
			q.ids = &v
		}
	}
	return q, true
}
func comma(v string) []string {
	out := []string{}
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
func (q listQuery) filter() (sessionsrepo.ListFilter, error) {
	f := sessionsrepo.ListFilter{Archived: q.archived, Kind: q.kind, Source: q.source, Status: q.status, Foreground: q.foreground}
	if q.kind != nil && *q.kind != "agent" && *q.kind != "connection" {
		n := uint32(0)
		return sessionsrepo.ListFilter{Limit: &n}, nil
	}
	if q.limit != nil {
		n := *q.limit
		if n < 1 {
			n = 1
		}
		if n > 1000 {
			n = 1000
		}
		f.Limit = &n
	}
	if q.before != nil {
		v, e := chronotime.ParseRFC3339(*q.before)
		if e != nil {
			return f, core.Error{Kind: core.Invalid, Detail: "before must be an RFC 3339 timestamp"}
		}
		s := v.RFC3339()
		f.Before = &s
	}
	if q.ids != nil {
		ids := comma(*q.ids)
		if len(ids) > 64 {
			return f, core.Error{Kind: core.Invalid, Detail: "ids accepts at most 64 entries"}
		}
		f.IDs = &ids
	}
	if q.withSources != nil {
		f.WithSources = comma(*q.withSources)
		if len(f.WithSources) > 64 {
			return f, core.Error{Kind: core.Invalid, Detail: "too many with_sources"}
		}
	}
	return f, nil
}
