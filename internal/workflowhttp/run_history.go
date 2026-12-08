package workflowhttp

import (
	"net/http"
	"strconv"
	"strings"

	"otto/internal/auth"
	"otto/internal/sourceform"
	"otto/internal/workflows"
)

func (h *Handler) runHistory(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	filter, ok := historyFilter(w, r.URL.RawQuery)
	if !ok {
		return
	}
	if err := h.o.Policy.Workspace(r.Context(), a, p["wid"], auth.Viewer); err != nil {
		problem(w, r, err)
		return
	}
	page, err := h.o.Store.RunHistory(r.Context(), p["wid"], filter)
	result(w, r, page, err)
}

func historyFilter(w http.ResponseWriter, raw string) (workflows.RunHistoryFilter, bool) {
	var filter workflows.RunHistoryFilter
	seen := map[string]bool{}
	for _, pair := range sourceform.Pairs(raw) {
		switch pair.Key {
		case "limit", "summary", "q", "status", "workflow_id", "attention", "cursor":
		default:
			continue
		}
		if seen[pair.Key] {
			httpQueryError(w, "duplicate field `"+pair.Key+"`")
			return filter, false
		}
		seen[pair.Key] = true
		switch pair.Key {
		case "summary":
			if pair.Value != "true" && pair.Value != "false" {
				httpQueryError(w, "summary: provided string was not `true` or `false`")
				return filter, false
			}
		case "q":
			filter.Query = pair.Value
		case "status":
			for _, status := range strings.Split(pair.Value, ",") {
				if status = strings.TrimSpace(status); status != "" {
					filter.Statuses = append(filter.Statuses, status)
				}
			}
		case "workflow_id":
			filter.WorkflowID = &pair.Value
		case "cursor":
			filter.Cursor = &pair.Value
		case "limit", "attention":
			width := 32
			if pair.Key == "attention" {
				width = 8
			}
			n, err := strconv.ParseUint(strings.TrimPrefix(pair.Value, "+"), 10, width)
			if err != nil {
				message := integerError(pair.Value, true)
				if message == "" {
					message = "number too large to fit in target type"
				}
				httpQueryError(w, pair.Key+": "+message)
				return filter, false
			}
			if pair.Key == "limit" {
				limit := uint32(n)
				filter.Limit = &limit
			} else {
				filter.Attention = n == 1
			}
		}
	}
	return filter, true
}
