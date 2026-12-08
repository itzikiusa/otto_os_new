package brokershttp

import (
	"net/http"
	"strconv"
	"strings"

	"otto/internal/auth"
	"otto/internal/brokers"
	"otto/internal/httpjson"
)

type schemaSubjectsPage struct {
	Items  []brokers.SchemaSubject `json:"items"`
	Total  int                     `json:"total"`
	Offset int                     `json:"offset"`
	Limit  int                     `json:"limit"`
}

func (h *Handler) schemaSubjects(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
	if _, e := h.authorize(r, a, p["id"], auth.Viewer); e != nil {
		problem(w, r, e)
		return
	}
	summary, ok := queryBool(w, r, "summary")
	if !ok {
		return
	}
	offsetRaw, hasOffset, ok := srQueryUint(w, r, "offset")
	if !ok {
		return
	}
	limitRaw, hasLimit, ok := srQueryUint(w, r, "limit")
	if !ok {
		return
	}
	q, hasQ, ok := srQueryString(w, r, "q")
	if !ok {
		return
	}
	subjects, e := h.o.Service.SchemaSubjects(r.Context(), p["id"])
	if e != nil {
		problem(w, r, e)
		return
	}
	if !summary && !hasOffset && !hasLimit && !hasQ {
		write(w, r, 200, subjects)
		return
	}
	limit := 50
	if hasLimit {
		if limitRaw < 1 {
			limit = 1
		} else if limitRaw > 200 {
			limit = 200
		} else {
			limit = int(limitRaw)
		}
	}
	write(w, r, 200, paginateSchemaSubjects(subjects, offsetRaw, limit, q, summary))
}

func paginateSchemaSubjects(subjects []brokers.SchemaSubject, offsetRaw uint64, limit int, query string, summary bool) schemaSubjectsPage {
	if limit < 1 {
		limit = 1
	} else if limit > 200 {
		limit = 200
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	filtered := make([]brokers.SchemaSubject, 0, len(subjects))
	for _, item := range subjects {
		if needle != "" && !strings.Contains(strings.ToLower(item.Subject), needle) && !strings.Contains(strings.ToLower(item.SchemaType), needle) {
			continue
		}
		if summary {
			item.Schema = ""
		}
		filtered = append(filtered, item)
	}
	total := len(filtered)
	offset := total
	if offsetRaw < uint64(total) {
		offset = int(offsetRaw)
	}
	end := total
	if total-offset > limit {
		end = offset + limit
	}
	items := make([]brokers.SchemaSubject, 0, end-offset)
	items = append(items, filtered[offset:end]...)
	return schemaSubjectsPage{
		Items:  items,
		Total:  total,
		Offset: offset,
		Limit:  limit,
	}
}

func srQueryString(w http.ResponseWriter, r *http.Request, name string) (string, bool, bool) {
	seen := false
	value := ""
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		parts := strings.SplitN(pair, "=", 2)
		if formDecode(parts[0]) != name {
			continue
		}
		raw := ""
		if len(parts) > 1 {
			raw = formDecode(parts[1])
		}
		if seen {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+name+"`")
			return "", false, false
		}
		seen = true
		value = raw
	}
	return value, seen, true
}

func srQueryUint(w http.ResponseWriter, r *http.Request, name string) (uint64, bool, bool) {
	raw, seen, ok := srQueryString(w, r, name)
	if !ok || !seen {
		return 0, seen, ok
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		httpjson.Text(w, 400, "Failed to deserialize query string: invalid integer for `"+name+"`")
		return 0, false, false
	}
	return value, true, true
}
