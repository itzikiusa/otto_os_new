package skillrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/skillmodel"
	"otto/internal/state"
)

type Reviews struct{ store *state.Store }

func NewReviews(s *state.Store) *Reviews { return &Reviews{store: s} }
func (r *Reviews) UsesStore(s *state.Store) bool {
	return r != nil && s != nil && r.store == s && s.Reader != nil && s.Writer != nil
}
func reviewError(label string, e error) error {
	if e == nil {
		return nil
	}
	var domain core.Error
	if errors.As(e, &domain) {
		return e
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}

const reviewColumns = `id,workspace_id,skill_name,skill_source,status,agent_mode,instructions,agents_json,fix_json,static_json,summary_json,error,created_at,updated_at`

type reviewScanner interface{ Scan(...any) error }

func scanReview(row reviewScanner) (skillmodel.SkillReview, error) {
	var v skillmodel.SkillReview
	var a string
	var f, s, u sql.NullString
	var created, updated string
	e := row.Scan(&v.ID, &v.WorkspaceID, &v.SkillName, &v.SkillSource, &v.Status, &v.AgentMode, &v.Instructions, &a, &f, &s, &u, &v.Error, &created, &updated)
	if e != nil {
		return v, e
	}
	v.Agents = []skillmodel.SkillReviewAgent{}
	if e = json.Unmarshal([]byte(a), &v.Agents); e != nil {
		v.Agents = []skillmodel.SkillReviewAgent{}
	}
	if f.Valid {
		var x skillmodel.SkillReviewAgent
		if json.Unmarshal([]byte(f.String), &x) == nil {
			v.FixAgent = &x
		}
	}
	if s.Valid {
		var x skillmodel.SkillStaticReport
		if json.Unmarshal([]byte(s.String), &x) == nil {
			v.StaticReport = &x
		}
	}
	if u.Valid {
		var x skillmodel.SkillReviewSummary
		if json.Unmarshal([]byte(u.String), &x) == nil {
			v.Summary = &x
		}
	}
	if v.CreatedAt, e = evalTimestamp(created); e != nil {
		return v, e
	}
	if v.UpdatedAt, e = evalTimestamp(updated); e != nil {
		return v, e
	}
	return v, nil
}
func (r *Reviews) Create(ctx context.Context, ws, name, source, mode, instructions string, by *string) (skillmodel.SkillReview, error) {
	id := core.NewID()
	now := chronotime.Now().RFC3339()
	_, e := r.store.Writer.ExecContext(ctx, `INSERT INTO skill_reviews(id,workspace_id,skill_name,skill_source,status,agent_mode,instructions,agents_json,created_by,created_at,updated_at)VALUES(?,?,?,?,'running',?,?,'[]',?,?,?)`, id, ws, name, source, mode, instructions, by, now, now)
	if e != nil {
		return skillmodel.SkillReview{}, reviewError("create skill review", e)
	}
	return r.Get(ctx, id)
}
func (r *Reviews) Get(ctx context.Context, id string) (skillmodel.SkillReview, error) {
	v, e := scanReview(r.store.Reader.QueryRowContext(ctx, `SELECT `+reviewColumns+` FROM skill_reviews WHERE id=?`, id))
	if errors.Is(e, sql.ErrNoRows) {
		return v, core.Error{Kind: core.NotFound, Detail: "skill review '" + id + "'"}
	}
	return v, reviewError("get skill review", e)
}
func (r *Reviews) List(ctx context.Context, ws string) ([]skillmodel.SkillReview, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT `+reviewColumns+` FROM skill_reviews WHERE workspace_id=? ORDER BY created_at DESC`, ws)
	if e != nil {
		return nil, reviewError("list skill reviews", e)
	}
	defer rows.Close()
	out := []skillmodel.SkillReview{}
	for rows.Next() {
		v, e := scanReview(rows)
		if e != nil {
			return nil, reviewError("list skill reviews", e)
		}
		out = append(out, v)
	}
	return out, reviewError("list skill reviews", rows.Err())
}
func (r *Reviews) touch(ctx context.Context, id, column string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return reviewError("serialize skill review json", e)
	}
	_, e = r.store.Writer.ExecContext(ctx, `UPDATE skill_reviews SET `+column+`=?,updated_at=? WHERE id=?`, string(b), chronotime.Now().RFC3339(), id)
	return reviewError("update skill review json", e)
}
func (r *Reviews) SetAgents(ctx context.Context, id string, a []skillmodel.SkillReviewAgent) error {
	if a == nil {
		a = []skillmodel.SkillReviewAgent{}
	}
	return r.touch(ctx, id, "agents_json", a)
}
func (r *Reviews) SetStatic(ctx context.Context, id string, v skillmodel.SkillStaticReport) error {
	return r.touch(ctx, id, "static_json", v)
}
func (r *Reviews) SetSummary(ctx context.Context, id string, v skillmodel.SkillReviewSummary) error {
	return r.touch(ctx, id, "summary_json", v)
}
func (r *Reviews) SetFix(ctx context.Context, id string, v skillmodel.SkillReviewAgent) error {
	return r.touch(ctx, id, "fix_json", v)
}
func (r *Reviews) SetAgentAt(ctx context.Context, id string, index uint64, a skillmodel.SkillReviewAgent) error {
	b, e := json.Marshal(a)
	if e != nil {
		return reviewError("serialize agent", e)
	}
	_, e = r.store.Writer.ExecContext(ctx, `UPDATE skill_reviews SET agents_json=json_replace(agents_json,?,json(?)),updated_at=? WHERE id=?`, fmt.Sprintf("$[%d]", index), string(b), chronotime.Now().RFC3339(), id)
	return reviewError("set skill review agent", e)
}
func (r *Reviews) ClaimRetry(ctx context.Context, id string, index uint64, a skillmodel.SkillReviewAgent) (bool, error) {
	b, e := json.Marshal(a)
	if e != nil {
		return false, reviewError("serialize agent", e)
	}
	res, e := r.store.Writer.ExecContext(ctx, `UPDATE skill_reviews SET status='running',error=NULL,summary_json=NULL,agents_json=json_replace(agents_json,?,json(?)),updated_at=? WHERE id=? AND status IN ('done','error') AND (fix_json IS NULL OR json_extract(fix_json,'$.status') IN ('done','error','cancelled'))`, fmt.Sprintf("$[%d]", index), string(b), chronotime.Now().RFC3339(), id)
	if e != nil {
		return false, reviewError("claim skill review retry", e)
	}
	n, e := res.RowsAffected()
	return n == 1, reviewError("claim skill review retry", e)
}
func (r *Reviews) ClaimFix(ctx context.Context, id string, a skillmodel.SkillReviewAgent) (bool, error) {
	return r.claimFix(ctx, id, a, nil)
}
func (r *Reviews) ClaimFixSnapshot(ctx context.Context, v skillmodel.SkillReview, a skillmodel.SkillReviewAgent) (bool, error) {
	at := v.UpdatedAt.RFC3339()
	return r.claimFix(ctx, v.ID, a, &at)
}
func (r *Reviews) claimFix(ctx context.Context, id string, a skillmodel.SkillReviewAgent, expected *string) (bool, error) {
	b, e := json.Marshal(a)
	if e != nil {
		return false, reviewError("serialize fix agent", e)
	}
	res, e := r.store.Writer.ExecContext(ctx, `UPDATE skill_reviews SET fix_json=?,updated_at=? WHERE id=? AND status='done' AND (fix_json IS NULL OR CASE WHEN json_valid(fix_json) THEN json_extract(fix_json,'$.status') IN ('done','error','cancelled') ELSE 0 END) AND (? IS NULL OR updated_at=?)`, string(b), chronotime.Now().RFC3339(), id, expected, expected)
	if e != nil {
		return false, reviewError("claim skill fixer", e)
	}
	n, e := res.RowsAffected()
	return n == 1, reviewError("claim skill fixer", e)
}
func (r *Reviews) SetStatus(ctx context.Context, id, status string, note *string) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE skill_reviews SET status=?,error=?,updated_at=? WHERE id=? AND (status!='cancelled' OR ?='cancelled')`, status, note, chronotime.Now().RFC3339(), id, status)
	return reviewError("set skill review status", e)
}
func (r *Reviews) Delete(ctx context.Context, id string) error {
	_, e := r.store.Writer.ExecContext(ctx, `DELETE FROM skill_reviews WHERE id=?`, id)
	return reviewError("delete skill review", e)
}
func (r *Reviews) FailRunning(ctx context.Context) (uint64, error) {
	var count uint64
	phase := "begin skill review recovery"
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		phase = "read interrupted skill reviews"
		rows, e := tx.QueryContext(ctx, `SELECT `+reviewColumns+` FROM skill_reviews WHERE status='running' OR EXISTS(SELECT 1 FROM json_each(agents_json) WHERE json_extract(value,'$.status') IN ('pending','running','waiting')) OR json_extract(fix_json,'$.status') IN ('pending','running','waiting')`)
		if e != nil {
			return reviewError("read interrupted skill reviews", e)
		}
		all := []skillmodel.SkillReview{}
		for rows.Next() {
			v, e := scanReview(rows)
			if e != nil {
				rows.Close()
				return e
			}
			all = append(all, v)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		for _, v := range all {
			const reason = "interrupted by daemon restart; inspect partial work before retrying"
			terminalize := func(a *skillmodel.SkillReviewAgent) {
				if a.Status == "pending" || a.Status == "running" || a.Status == "waiting" {
					a.Status = "error"
					a.Note = reason
				}
			}
			for i := range v.Agents {
				terminalize(&v.Agents[i])
			}
			if v.FixAgent != nil {
				terminalize(v.FixAgent)
			}
			if v.Status == "running" {
				v.Status = "error"
				s := reason
				v.Error = &s
			}
			a, e := json.Marshal(v.Agents)
			if e != nil {
				return e
			}
			var f *string
			if v.FixAgent != nil {
				b, e := json.Marshal(v.FixAgent)
				if e != nil {
					return e
				}
				s := string(b)
				f = &s
			}
			_, e = tx.ExecContext(ctx, `UPDATE skill_reviews SET status=?,error=?,agents_json=?,fix_json=?,updated_at=? WHERE id=?`, v.Status, v.Error, string(a), f, chronotime.Now().RFC3339(), v.ID)
			if e != nil {
				return reviewError("recover skill review", e)
			}
		}
		count = uint64(len(all))
		phase = "commit skill review recovery"
		return nil
	})
	if e != nil {
		return 0, reviewError(phase, e)
	}
	return count, nil
}
