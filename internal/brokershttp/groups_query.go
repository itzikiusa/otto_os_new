package brokershttp

import (
	"net/http"
	"strconv"
	"strings"

	"otto/internal/auth"
	"otto/internal/httpjson"
)

type listGroupsQuery struct {
	since      *uint64
	generation *uint64
	view       *string
}

func parseListGroupsQuery(w http.ResponseWriter, r *http.Request) (listGroupsQuery, bool) {
	var q listGroupsQuery
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		parts := strings.SplitN(pair, "=", 2)
		key := formDecode(parts[0])
		raw := ""
		if len(parts) > 1 {
			raw = formDecode(parts[1])
		}
		switch key {
		case "since":
			if q.since != nil {
				httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `since`")
				return listGroupsQuery{}, false
			}
			v, err := strconv.ParseUint(raw, 10, 64)
			if err != nil {
				httpjson.Text(w, 400, "Failed to deserialize query string: invalid `since` value")
				return listGroupsQuery{}, false
			}
			q.since = &v
		case "generation":
			if q.generation != nil {
				httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `generation`")
				return listGroupsQuery{}, false
			}
			v, err := strconv.ParseUint(raw, 10, 64)
			if err != nil {
				httpjson.Text(w, 400, "Failed to deserialize query string: invalid `generation` value")
				return listGroupsQuery{}, false
			}
			q.generation = &v
		case "view":
			if q.view != nil {
				httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `view`")
				return listGroupsQuery{}, false
			}
			if raw != "catalog" {
				httpjson.Text(w, 400, "Failed to deserialize query string: invalid `view` value")
				return listGroupsQuery{}, false
			}
			v := raw
			q.view = &v
		}
	}
	if q.generation != nil && q.since == nil {
		httpjson.Text(w, 400, "Failed to deserialize query string: `generation` requires `since`")
		return listGroupsQuery{}, false
	}
	if q.since != nil && q.view != nil {
		httpjson.Text(w, 400, "Failed to deserialize query string: `since` cannot be combined with `view`")
		return listGroupsQuery{}, false
	}
	return q, true
}

func (h *Handler) handleListGroups(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
	if _, e := h.authorize(r, a, p["id"], auth.Viewer); e != nil {
		problem(w, r, e)
		return
	}
	q, ok := parseListGroupsQuery(w, r)
	if !ok {
		return
	}
	s := h.o.Service
	if q.since != nil {
		v, e := s.ListGroupsDeltas(r.Context(), p["id"], q.generation, *q.since)
		respond(w, r, 200, v, e)
		return
	}
	if q.view != nil && *q.view == "catalog" {
		v, e := s.ListGroupsCatalog(r.Context(), p["id"])
		respond(w, r, 200, v, e)
		return
	}
	v, e := s.ListGroups(r.Context(), p["id"])
	respond(w, r, 200, v, e)
}
