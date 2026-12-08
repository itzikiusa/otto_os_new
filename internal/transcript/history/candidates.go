package history

import (
	"context"
	"database/sql"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"sort"
	"strings"
)

type CursorPoint struct{ At, Key string }
type PageRequest struct {
	Workspace, Owner string
	Admin            bool
	Status, CWD      *string
	Before           *CursorPoint
	Budget           int
}
type Candidate struct {
	Key, At       string
	Session       *sessionmodel.Session
	Indexed       *IndexRow
	PersistedPath *string
}

// withTail preserves the one authoritative session decoder while letting its
// SELECT fetch transcript-specific metadata in the same bounded SQL statement.
type withTail struct {
	row  *sql.Rows
	tail []any
}

func (s withTail) Scan(dest ...any) error { return s.row.Scan(append(dest, s.tail...)...) }
func (r *IndexRepo) Candidates(ctx context.Context, req PageRequest) ([]Candidate, error) {
	limit := max(1, min(req.Budget, 4000)) + 1
	var q strings.Builder
	q.WriteString("SELECT " + sessionsrepo.Columns() + ",transcript_path,last_active_at FROM sessions WHERE kind='agent' AND workspace_id=?")
	args := []any{req.Workspace}
	if !req.Admin {
		q.WriteString(" AND created_by=?")
		args = append(args, req.Owner)
	}
	if req.Status != nil {
		q.WriteString(" AND status=?")
		args = append(args, *req.Status)
	}
	var cwdPrefix *string
	if req.CWD != nil {
		p := strings.TrimRight(*req.CWD, "/") + "/"
		cwdPrefix = &p
		q.WriteString(" AND (cwd=? OR instr(cwd,?)=1)")
		args = append(args, *req.CWD, p)
	}
	var beforeAt, beforeKey *string
	if req.Before != nil {
		beforeAt, beforeKey = &req.Before.At, &req.Before.Key
		q.WriteString(" AND last_active_at<=? AND (last_active_at<? OR id>?)")
		args = append(args, req.Before.At, req.Before.At, req.Before.Key)
	}
	q.WriteString(" ORDER BY last_active_at DESC,id ASC LIMIT ?")
	args = append(args, limit)
	rows, e := r.store.Reader.QueryContext(ctx, q.String(), args...)
	if e != nil {
		return nil, dbError("history candidates", e)
	}
	out := []Candidate{}
	for rows.Next() {
		var persisted *string
		var at string
		s, e := sessionsrepo.ScanRow(withTail{rows, []any{&persisted, &at}})
		if e != nil {
			rows.Close()
			return nil, dbError("history candidates", e)
		}
		out = append(out, Candidate{Key: s.ID, At: at, Session: &s, PersistedPath: persisted})
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, dbError("history candidates", e)
	}
	if req.Admin && (req.Status == nil || *req.Status == "on_disk") {
		indexed, e := r.query(ctx, "history indexed candidates", `SELECT `+"t."+strings.ReplaceAll(columns, ",", ",t.")+` FROM transcript_index t WHERE NOT EXISTS (SELECT 1 FROM sessions s WHERE s.transcript_path=t.path) AND (t.provider_session_id IS NULL OR NOT EXISTS (SELECT 1 FROM sessions s WHERE s.provider_session_id=t.provider_session_id)) AND (? IS NULL OR COALESCE(t.cwd,'')=? OR instr(COALESCE(t.cwd,''),?)=1) AND (? IS NULL OR COALESCE(t.last_active_at,t.started_at,'')<? OR (COALESCE(t.last_active_at,t.started_at,'')=? AND 'path:'||t.path>?)) ORDER BY COALESCE(t.last_active_at,t.started_at,'') DESC,t.path ASC LIMIT ?`, req.CWD, req.CWD, cwdPrefix, beforeAt, beforeAt, beforeAt, beforeKey, limit)
		if e != nil {
			return nil, e
		}
		for _, row := range indexed {
			at := ""
			if row.LastActiveAt != nil {
				at = *row.LastActiveAt
			} else if row.StartedAt != nil {
				at = *row.StartedAt
			}
			out = append(out, Candidate{Key: "path:" + row.Path, At: at, Indexed: &row})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At > out[j].At
		}
		return out[i].Key < out[j].Key
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
