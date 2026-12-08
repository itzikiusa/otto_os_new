package insights

import (
	"net/http"
	"otto/internal/insightsroute"
)

func query(w http.ResponseWriter, r *http.Request, fields map[string]string) (map[string]any, bool) {
	return insightsroute.Query(w, r, fields)
}
