package findingsrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/findingmodel"
	"otto/internal/state"
	"strings"
	"time"
)

type Repository struct{ store *state.Store }

func New(store *state.Store) *Repository { return &Repository{store: store} }

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}
type row map[string]any

func dbError(label string, err error) error {
	if err == nil {
		return nil
	}
	var domain core.Error
	if errors.As(err, &domain) {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + err.Error()}
}
func rows(ctx context.Context, q queryer, label, query string, args ...any) ([]row, error) {
	rs, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, dbError(label, err)
	}
	defer rs.Close()
	cols, err := rs.Columns()
	if err != nil {
		return nil, dbError(label, err)
	}
	out := []row{}
	for rs.Next() {
		values := make([]any, len(cols))
		pointers := make([]any, len(cols))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err = rs.Scan(pointers...); err != nil {
			return nil, dbError(label, err)
		}
		r := row{}
		for i, c := range cols {
			r[c] = values[i]
		}
		out = append(out, r)
	}
	return out, dbError(label, rs.Err())
}
func one(ctx context.Context, q queryer, label, query string, args ...any) (row, error) {
	items, err := rows(ctx, q, label, query, args...)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, dbError(label, sql.ErrNoRows)
	}
	return items[0], nil
}
func text(r row, k string) string {
	switch v := r[k].(type) {
	case string:
		return v
	case []byte:
		return string(v)
	}
	return ""
}
func optional(r row, k string) *string {
	if r[k] == nil {
		return nil
	}
	s := text(r, k)
	return &s
}
func integer(r row, k string, missing int64) int64 {
	if n, ok := r[k].(int64); ok {
		return n
	}
	return missing
}
func optionalInt(r row, k string) *int64 {
	if n, ok := r[k].(int64); ok {
		return &n
	}
	return nil
}
func optionalUint(r row, k string) *uint32 {
	if n := optionalInt(r, k); n != nil {
		u := uint32(*n)
		return &u
	}
	return nil
}
func narrow(r row) ReviewFindingRow {
	state, ok := ParseState(text(r, "state"))
	if !ok {
		state = StateOpen
	}
	severity := text(r, "severity")
	if r["severity"] == nil {
		severity = "info"
	}
	return ReviewFindingRow{ID: text(r, "id"), ReviewID: text(r, "review_id"), Fingerprint: text(r, "fingerprint"), Path: optional(r, "path"), Line: optionalInt(r, "line"), Severity: severity, Category: optional(r, "category"), Body: text(r, "body"), State: state, FixSessionID: optional(r, "fix_session_id"), UpdatedAt: text(r, "updated_at")}
}
func full(r row) findingmodel.Finding {
	status, ok := findingmodel.ParseStatus(text(r, "status"))
	if !ok {
		status = findingmodel.StatusOpen
	}
	detection := text(r, "state")
	if r["state"] == nil {
		detection = "open"
	}
	var pr *uint64
	if n := integer(r, "pr_number", 0); n > 0 {
		u := uint64(n)
		pr = &u
	}
	return findingmodel.Finding{ID: text(r, "id"), ReviewID: text(r, "review_id"), WorkspaceID: text(r, "workspace_id"), RepoID: text(r, "repo_id"), PRNumber: pr, Fingerprint: text(r, "fingerprint"), Severity: findingmodel.NormalizeSeverity(text(r, "severity")), Category: optional(r, "category"), Path: optional(r, "path"), Line: optionalUint(r, "line"), LineEnd: optionalUint(r, "line_end"), Title: text(r, "title"), Body: text(r, "body"), Evidence: text(r, "evidence"), AgentReasoningSummary: text(r, "agent_reasoning_summary"), SuggestedFix: optional(r, "suggested_fix"), Status: status, LinkedCommit: optional(r, "linked_commit"), LinkedTest: optional(r, "linked_test"), Reviewer: text(r, "reviewer"), State: detection, Regressed: detection == "regressed", RequiresHumanApproval: integer(r, "requires_human_approval", 0) != 0, ApprovalDecision: optional(r, "approval_decision"), ApprovedBy: optional(r, "approved_by"), ApprovedAt: optional(r, "approved_at"), JiraKey: optional(r, "jira_key"), JiraURL: optional(r, "jira_url"), ProducedByAgent: optional(r, "produced_by_agent"), RepoRuleID: optional(r, "repo_rule_id"), FixSessionID: optional(r, "fix_session_id"), OccurrenceCount: integer(r, "occurrence_count", 1), CreatedAt: text(r, "created_at"), UpdatedAt: text(r, "updated_at")}
}
func timestamp() string {
	t := time.Now().UTC()
	base := t.Format("2006-01-02T15:04:05")
	ns := t.Nanosecond()
	switch {
	case ns == 0:
	case ns%1000000 == 0:
		base += fmt.Sprintf(".%03d", ns/1000000)
	case ns%1000 == 0:
		base += fmt.Sprintf(".%06d", ns/1000)
	default:
		base += fmt.Sprintf(".%09d", ns)
	}
	return base + "+00:00"
}
func (r *Repository) Get(ctx context.Context, id string) (ReviewFindingRow, error) {
	row, err := one(ctx, r.store.Reader, "get finding", "SELECT * FROM review_findings WHERE id = ?", id)
	if err != nil {
		return ReviewFindingRow{}, err
	}
	return narrow(row), nil
}
func getFull(ctx context.Context, q queryer, id string) (findingmodel.Finding, error) {
	row, err := one(ctx, q, "get full finding", "SELECT * FROM review_findings WHERE id = ?", id)
	if err != nil {
		return findingmodel.Finding{}, err
	}
	return full(row), nil
}
func (r *Repository) GetFull(ctx context.Context, id string) (findingmodel.Finding, error) {
	return getFull(ctx, r.store.Reader, id)
}
func (r *Repository) ListForReview(ctx context.Context, id string) ([]ReviewFindingRow, error) {
	items, err := rows(ctx, r.store.Reader, "list findings for review", "SELECT * FROM review_findings WHERE review_id = ? ORDER BY severity DESC, path, line", id)
	out := make([]ReviewFindingRow, 0, len(items))
	for _, row := range items {
		out = append(out, narrow(row))
	}
	return out, err
}
func (r *Repository) ListFullForReview(ctx context.Context, id string) ([]findingmodel.Finding, error) {
	items, err := rows(ctx, r.store.Reader, "list full findings", "SELECT * FROM review_findings WHERE review_id = ? ORDER BY created_at", id)
	out := make([]findingmodel.Finding, 0, len(items))
	for _, row := range items {
		out = append(out, full(row))
	}
	return out, err
}
func (r *Repository) Upsert(ctx context.Context, f NewFinding) (findingmodel.Finding, bool, error) {
	return r.UpsertTracked(ctx, f, nil)
}
func (r *Repository) UpsertTracked(ctx context.Context, f NewFinding, legacy *string) (out findingmodel.Finding, created bool, err error) {
	err = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		now := timestamp()
		pr := int64(0)
		if f.PRNumber != nil {
			pr = int64(*f.PRNumber)
		}
		old := f.Fingerprint
		if legacy != nil {
			old = *legacy
		}
		matches, e := rows(ctx, tx, "upsert finding lookup", `SELECT id FROM review_findings WHERE workspace_id = ? AND repo_id = ? AND pr_number = ? AND fingerprint IN (?, ?) ORDER BY (fingerprint = ?) DESC, updated_at DESC LIMIT 1`, f.WorkspaceID, f.RepoID, pr, f.Fingerprint, old, f.Fingerprint)
		if e != nil {
			return e
		}
		id := core.NewID()
		if len(matches) > 0 {
			id = text(matches[0], "id")
			_, e = tx.ExecContext(ctx, `UPDATE review_findings SET state = CASE WHEN state IN ('resolved', 'declined') THEN 'regressed' ELSE state END, review_id = ?, last_seen_run = ?, last_seen_review_id = ?, fingerprint = ?, path = COALESCE(?, path), line = ?, line_end = ?, occurrence_count = occurrence_count + 1, updated_at = ? WHERE id = ?`, f.ReviewID, f.RunID, f.ReviewID, f.Fingerprint, f.Path, f.Line, f.LineEnd, now, id)
			if e != nil {
				return dbError("upsert finding update", e)
			}
		} else {
			created = true
			_, e = tx.ExecContext(ctx, `INSERT INTO review_findings (id, workspace_id, repo_id, pr_number, review_id, fingerprint, path, line, line_end, severity, category, title, body, evidence, agent_reasoning_summary, suggested_fix, reviewer, produced_by_agent, status, state, first_seen_review_id, last_seen_review_id, first_seen_run, last_seen_run, occurrence_count, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'open', 'open', ?, ?, ?, ?, 1, ?, ?)`, id, f.WorkspaceID, f.RepoID, pr, f.ReviewID, f.Fingerprint, f.Path, f.Line, f.LineEnd, string(findingmodel.NormalizeSeverity(f.Severity)), f.Category, f.Title, f.Body, f.Evidence, f.AgentReasoningSummary, f.SuggestedFix, f.Reviewer, f.ProducedByAgent, f.ReviewID, f.ReviewID, f.RunID, f.RunID, now, now)
			if e != nil {
				return dbError("upsert finding insert", e)
			}
		}
		out, e = getFull(ctx, tx, id)
		return e
	})
	return out, created, dbError("upsert finding", err)
}
func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }
func (r *Repository) ResolveAbsentScoped(ctx context.Context, workspace, repo string, pr uint64, seen []string, run string, paths *[]string, branch *string) (count uint64, err error) {
	if paths != nil && len(*paths) == 0 {
		return 0, nil
	}
	query := `UPDATE review_findings SET state = 'resolved', last_seen_run = ?, updated_at = ? WHERE workspace_id = ? AND repo_id = ? AND pr_number = ? AND state IN ('open', 'fixing')`
	args := []any{run, timestamp(), workspace, repo, int64(pr)}
	if len(seen) > 0 {
		query += " AND fingerprint NOT IN (" + marks(len(seen)) + ")"
		for _, v := range seen {
			args = append(args, v)
		}
	}
	if paths != nil {
		query += " AND path IN (" + marks(len(*paths)) + ")"
		for _, v := range *paths {
			args = append(args, v)
		}
	}
	if branch != nil {
		query += " AND review_id IN (SELECT review_id FROM review_run_context WHERE source_branch = ?)"
		args = append(args, *branch)
	}
	err = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		result, e := tx.ExecContext(ctx, query, args...)
		if e != nil {
			return e
		}
		n, e := result.RowsAffected()
		count = uint64(n)
		return e
	})
	return count, dbError("resolve absent findings", err)
}
func (r *Repository) SetState(ctx context.Context, reviewID, fingerprint string, state FindingState, fixSessionID *string) (out ReviewFindingRow, err error) {
	err = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `UPDATE review_findings SET state = ?, fix_session_id = ?, updated_at = ? WHERE review_id = ? AND fingerprint = ?`, string(state), fixSessionID, timestamp(), reviewID, fingerprint)
		if e != nil {
			return dbError("set finding state", e)
		}
		row, e := one(ctx, tx, "get finding after state update", `SELECT * FROM review_findings WHERE review_id = ? AND fingerprint = ? LIMIT 1`, reviewID, fingerprint)
		if e == nil {
			out = narrow(row)
		}
		return e
	})
	return out, dbError("set finding state", err)
}
func (r *Repository) SetStatus(ctx context.Context, id string, to findingmodel.FindingStatus, actor string) (out findingmodel.Finding, err error) {
	err = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		cur, e := getFull(ctx, tx, id)
		if e != nil {
			return e
		}
		if cur.Status != to && !cur.Status.CanTransition(to) {
			return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("illegal finding transition %s -> %s", cur.Status, to)}
		}
		_, e = tx.ExecContext(ctx, `UPDATE review_findings SET status = ?, reviewer = ?, updated_at = ? WHERE id = ?`, string(to), actor, timestamp(), id)
		if e != nil {
			return dbError("set finding status", e)
		}
		out, e = getFull(ctx, tx, id)
		return e
	})
	return out, dbError("set finding status", err)
}
func (r *Repository) SetFields(ctx context.Context, id string, p FindingPatch) (out findingmodel.Finding, err error) {
	err = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `UPDATE review_findings SET linked_commit = COALESCE(?, linked_commit), linked_test = COALESCE(?, linked_test), jira_key = COALESCE(?, jira_key), jira_url = COALESCE(?, jira_url), fix_session_id = COALESCE(?, fix_session_id), repo_rule_id = COALESCE(?, repo_rule_id), requires_human_approval = COALESCE(?, requires_human_approval), approved_by = COALESCE(?, approved_by), approved_at = COALESCE(?, approved_at), approval_decision = COALESCE(?, approval_decision), reviewer = COALESCE(?, reviewer), produced_by_agent = COALESCE(?, produced_by_agent), updated_at = ? WHERE id = ?`, p.LinkedCommit, p.LinkedTest, p.JiraKey, p.JiraURL, p.FixSessionID, p.RepoRuleID, p.RequiresHumanApproval, p.ApprovedBy, p.ApprovedAt, p.ApprovalDecision, p.Reviewer, p.ProducedByAgent, timestamp(), id)
		if e != nil {
			return dbError("set finding fields", e)
		}
		out, e = getFull(ctx, tx, id)
		return e
	})
	return out, dbError("set finding fields", err)
}
