package workflows

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"unicode/utf8"

	"otto/internal/chronotime"
)

const runHistoryWindow = 5000

type RunHistoryFilter struct {
	WorkflowID *string
	Query      string
	Statuses   []string
	Attention  bool
	Limit      *uint32
	Cursor     *string
}

type RunHistoryPage struct {
	Items      []RunHistoryItem `json:"items"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

func (s *Store) RunHistory(ctx context.Context, workspace string, filter RunHistoryFilter) (RunHistoryPage, error) {
	page := RunHistoryPage{Items: []RunHistoryItem{}}
	query := strings.TrimSpace(filter.Query)
	terms := strings.Fields(query)
	if utf8.RuneCountInString(query) > 200 {
		return page, invalid("q must be at most 200 characters")
	}
	if len(terms) > 8 {
		return page, invalid("q must have at most 8 terms")
	}
	statuses := make([]string, 0, 5)
	seen := map[RunStatus]bool{}
	for _, status := range filter.Statuses {
		value := RunStatus(status)
		if !validHistoryRunStatus(value) {
			return page, invalid(fmt.Sprintf("unknown status '%s'", status))
		}
		if !seen[value] {
			seen[value] = true
			statuses = append(statuses, status)
		}
	}
	limit := 30
	if filter.Limit != nil {
		limit = int(min(max(*filter.Limit, 1), 100))
	}
	var at, id string
	if filter.Cursor != nil {
		var split bool
		at, id, split = strings.Cut(*filter.Cursor, "|")
		if _, err := chronotime.ParseRFC3339(at); err != nil || !split || id == "" {
			return page, invalid("bad cursor")
		}
	}

	// Fresh Go and adopted release registries both carry a paused overview.
	// Adopted releases can also have saved goal attention states.
	attention := " AND status='running' AND waiting_approval=1"
	if s.db.IsExistingRelease() {
		attention = ` AND (status='running' OR hold_json IS NOT NULL)
			AND ((status='running' AND (attention>0 OR waiting_approval=1))
			OR (status='error' AND json_extract(hold_json,'$.kind') IN ('blocked','exhausted')))`
	}
	var querySQL strings.Builder
	querySQL.WriteString(`SELECT r.id,r.workflow_id,w.name,r.status,r.started_at,r.finished_at,r.error,
		r.input_json,r.overview_json,r.hold_json,r.rev,r.created_by,author.display_name,
		COALESCE(r.progress_json,r.nodes_json),COALESCE(v.graph_json,w.graph_json)
		FROM (SELECT * FROM workflow_runs WHERE workspace_id=?`)
	args := []any{workspace}
	if filter.Attention {
		querySQL.WriteString(attention)
	}
	if filter.WorkflowID != nil {
		querySQL.WriteString(" AND workflow_id=?")
		args = append(args, *filter.WorkflowID)
	}
	querySQL.WriteString(` ORDER BY started_at DESC,id DESC LIMIT ?) r
		JOIN workflows w ON w.id=r.workflow_id
		LEFT JOIN workflow_versions v ON v.workflow_id=r.workflow_id AND v.version=r.workflow_version
		LEFT JOIN users author ON author.id=r.created_by
		WHERE 1=1`)
	args = append(args, runHistoryWindow)
	if len(statuses) != 0 {
		querySQL.WriteString(" AND r.status IN (?" + strings.Repeat(",?", len(statuses)-1) + ")")
		for _, status := range statuses {
			args = append(args, status)
		}
	}
	escapeTerm := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)
	for _, term := range terms {
		querySQL.WriteString(` AND (w.name LIKE ? ESCAPE '\' OR r.input_json LIKE ? ESCAPE '\'
			OR COALESCE(r.error,'') LIKE ? ESCAPE '\' OR COALESCE(v.graph_json,w.graph_json) LIKE ? ESCAPE '\'
			OR COALESCE(r.progress_json,'') LIKE ? ESCAPE '\')`)
		pattern := "%" + escapeTerm.Replace(term) + "%"
		args = append(args, pattern, pattern, pattern, pattern, pattern)
	}
	if filter.Cursor != nil {
		querySQL.WriteString(" AND (r.started_at<? OR (r.started_at=? AND r.id<?))")
		args = append(args, at, at, id)
	}
	querySQL.WriteString(" ORDER BY r.started_at DESC,r.id DESC LIMIT ?")
	args = append(args, limit+1)
	rows, err := s.db.Reader.QueryContext(ctx, querySQL.String(), args...)
	if err != nil {
		return page, dbError("search runs", err)
	}
	defer rows.Close()
	var lastCursor string
	for rows.Next() {
		if len(page.Items) == limit {
			page.NextCursor = lastCursor
			break
		}
		item, cursor, err := readRunHistoryItem(rows)
		if err != nil {
			return page, dbError("read saved run", err)
		}
		page.Items = append(page.Items, item)
		lastCursor = cursor
	}
	return page, dbError("search runs", rows.Err())
}

func validHistoryRunStatus(status RunStatus) bool {
	switch status {
	case RunPending, RunRunning, RunSuccess, RunError, RunCanceled:
		return true
	default:
		return false
	}
}

func readRunHistoryItem(row *sql.Rows) (RunHistoryItem, string, error) {
	var item RunHistoryItem
	var started, input, nodes, graph string
	var finished, message, overview, hold, creator, displayName *string
	var rev int64
	if err := row.Scan(&item.ID, &item.WorkflowID, &item.WorkflowName, &item.Status, &started, &finished,
		&message, &input, &overview, &hold, &rev, &creator, &displayName, &nodes, &graph); err != nil {
		return item, "", err
	}
	if !validHistoryRunStatus(item.Status) {
		return item, "", fmt.Errorf("bad run status")
	}
	at, err := chronotime.ParseRFC3339(started)
	if err != nil {
		return item, "", err
	}
	item.StartedAt = at
	if finished != nil {
		when, err := chronotime.ParseRFC3339(*finished)
		if err != nil {
			return item, "", err
		}
		delta := when.Sub(at)
		ms := uint64(max(0, delta.NumSeconds()*1000+int64(delta.SubsecNanos())/1_000_000))
		item.FinishedAt, item.DurationMS = &when, &ms
	}
	item.fillSavedFields(input, nodes, graph, message, overview, rev, creator, displayName)
	if pause := pausedHold(item.Status, hold); pause != nil {
		item.Overview = pausedOverview(rev, pause, countRunSteps(nodes), item.Overview)
	}
	return item, started + "|" + item.ID, nil
}
