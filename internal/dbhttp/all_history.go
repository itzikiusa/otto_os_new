package dbhttp

import (
	"errors"
	"net/http"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/dbviewer"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"strconv"
	"strings"
)

type allHistoryQuery struct {
	workspaceID     *string
	connectionID    *string
	connectionIDs   *string
	search          *string
	beforeCreatedAt *string
	beforeID        *string
	limit           int64
}

type allHistoryConnSummary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type allHistoryCursor struct {
	BeforeCreatedAt string `json:"before_created_at"`
	BeforeID        string `json:"before_id"`
}

type allHistoryItem struct {
	dbviewer.HistoryEntry
	ConnName string `json:"connName"`
}

type allHistoryResponse struct {
	Items       []allHistoryItem        `json:"items"`
	Connections []allHistoryConnSummary `json:"connections"`
	NextCursor  *allHistoryCursor       `json:"next_cursor"`
	Skipped     int                     `json:"skipped"`
}

func parseAllHistoryQuery(w http.ResponseWriter, r *http.Request) (allHistoryQuery, bool) {
	q := allHistoryQuery{limit: 100}
	if r.URL.RawQuery == "" {
		return q, true
	}
	seen := make(map[string]bool, 7)
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		key, rawVal, _ := strings.Cut(pair, "=")
		key = formQueryComponent(key)
		switch key {
		case "workspace_id", "connection_id", "connection_ids", "search", "before_created_at", "before_id", "limit":
			if seen[key] {
				httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+key+"`")
				return allHistoryQuery{}, false
			}
			seen[key] = true
		default:
			continue
		}
		value := formQueryComponent(rawVal)
		switch key {
		case "workspace_id":
			v := value
			q.workspaceID = &v
		case "connection_id":
			v := value
			q.connectionID = &v
		case "connection_ids":
			v := value
			q.connectionIDs = &v
		case "search":
			v := value
			q.search = &v
		case "before_created_at":
			v := value
			q.beforeCreatedAt = &v
		case "before_id":
			v := value
			q.beforeID = &v
		case "limit":
			n, e := strconv.ParseInt(value, 10, 64)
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
				httpjson.Text(w, 400, "Failed to deserialize query string: limit: "+reason)
				return allHistoryQuery{}, false
			}
			q.limit = max(1, min(200, n))
		}
	}
	return q, true
}

func (h *handler) allHistory(w http.ResponseWriter, r *http.Request, user identity.User) {
	q, accepted := parseAllHistoryQuery(w, r)
	if !accepted {
		return
	}
	ctx := r.Context()
	db := h.o.DB
	candidates := make([]connectionsrepo.Connection, 0)
	if q.connectionID != nil {
		if c, e := db.GetConnection(ctx, *q.connectionID); e == nil {
			candidates = append(candidates, c)
		}
	} else if q.connectionIDs != nil && strings.TrimSpace(*q.connectionIDs) != "" {
		seen := make(map[string]bool)
		count := 0
		for _, part := range strings.Split(*q.connectionIDs, ",") {
			cid := strings.TrimSpace(part)
			if cid == "" {
				continue
			}
			count++
			if count > 50 {
				break
			}
			if seen[cid] {
				continue
			}
			seen[cid] = true
			if c, e := db.GetConnection(ctx, cid); e == nil {
				candidates = append(candidates, c)
			}
		}
	} else if q.workspaceID != nil {
		var e error
		candidates, e = db.ListVisibleConnections(ctx, *q.workspaceID)
		if e != nil {
			problem(w, r, e)
			return
		}
	}

	authorized := make([]allHistoryConnSummary, 0, len(candidates))
	names := make(map[string]string, len(candidates))
	connIDs := make([]string, 0, len(candidates))
	skipped := 0
	for i := range candidates {
		conn := candidates[i]
		if h.policy.connectionRole(ctx, user, conn, auth.Viewer) != nil || db.Authorize(ctx, conn.ID, user.ID, nil, "db_query") != nil {
			skipped++
			continue
		}
		names[conn.ID] = conn.Name
		connIDs = append(connIDs, conn.ID)
		authorized = append(authorized, allHistoryConnSummary{ID: conn.ID, Name: conn.Name})
	}

	entries, hasMore, e := db.ListMergedHistory(ctx, connIDs, user.ID, user.IsRoot, q.search, q.beforeCreatedAt, q.beforeID, q.limit)
	if e != nil {
		problem(w, r, e)
		return
	}
	var nextCursor *allHistoryCursor
	if hasMore && len(entries) > 0 {
		last := entries[len(entries)-1]
		nextCursor = &allHistoryCursor{
			BeforeCreatedAt: last.CreatedAt.RFC3339(),
			BeforeID:        last.ID,
		}
	}
	items := make([]allHistoryItem, 0, len(entries))
	for i := range entries {
		entry := entries[i]
		items = append(items, allHistoryItem{
			HistoryEntry: entry,
			ConnName:     names[entry.ConnectionID],
		})
	}
	writeJSON(w, r, 200, allHistoryResponse{
		Items:       items,
		Connections: authorized,
		NextCursor:  nextCursor,
		Skipped:     skipped,
	})
}
