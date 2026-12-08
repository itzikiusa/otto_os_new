package review

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/state"
)

// Repository borrows the store. It owns no background workers or database lifetime.
type Repository struct{ store *state.Store }

func NewRepository(s *state.Store) *Repository { return &Repository{store: s} }
func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func (r *Repository) exec(ctx context.Context, label, q string, args ...any) (int64, error) {
	res, e := r.store.Writer.ExecContext(ctx, q, args...)
	if e != nil {
		return 0, dbError(label, e)
	}
	n, e := res.RowsAffected()
	return n, dbError(label, e)
}
func (r *Repository) write(ctx context.Context, label, q string, args ...any) error {
	_, e := r.exec(ctx, label, q, args...)
	return e
}
func validStatus(s ReviewStatus) bool {
	return s == ReviewRunning || s == ReviewDone || s == ReviewError || s == ReviewCancelled
}
func validSeverity(s CommentSeverity) bool {
	return s == CommentInfo || s == CommentWarn || s == CommentBug
}
func validCommentState(s CommentState) bool {
	return s == CommentDraft || s == CommentApproved || s == CommentDeclined
}
func NormalizeCommentSeverity(s string) CommentSeverity {
	switch SeverityRank(s) {
	case 0, 1:
		return CommentBug
	case 2:
		return CommentWarn
	default:
		return CommentInfo
	}
}
func agentsJSON(a []AgentState) (string, error) {
	if a == nil {
		a = []AgentState{}
	}
	b, e := orderedjson.Marshal(a)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "serialize agents: " + e.Error()}
	}
	return string(b), nil
}
func agentJSON(a AgentState) (string, error) {
	b, e := orderedjson.Marshal(a)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "serialize agent: " + e.Error()}
	}
	return string(b), nil
}
func decodeAgents(s string) []AgentState {
	raw := []byte(s)
	_, n, e := serdejson.DecodeFieldPrefix(raw, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &agentStateSchema}})
	if e != nil || trim(string(raw[n:])) != "" {
		return []AgentState{}
	}
	var a []AgentState
	if json.Unmarshal(raw, &a) != nil {
		return []AgentState{}
	}
	return a
}
func parseTimestamp(s string) (chronotime.Time, error) {
	t, e := chronotime.ParseRFC3339(s)
	if e != nil {
		return t, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", s, e)}
	}
	return t, nil
}

type scanner interface{ Scan(...any) error }

func readComment(row scanner) (Comment, error) {
	var c Comment
	var line sql.NullInt64
	var posted int64
	var at string
	e := row.Scan(&c.ID, &c.ReviewID, &c.Path, &line, &c.Severity, &c.Body, &c.State, &posted, &at)
	if e != nil {
		return c, e
	}
	if line.Valid {
		v := uint32(line.Int64)
		c.Line = &v
	}
	c.Posted = posted != 0
	if !validSeverity(c.Severity) {
		return c, core.Error{Kind: core.Internal, Detail: "bad severity"}
	}
	if !validCommentState(c.State) {
		return c, core.Error{Kind: core.Internal, Detail: "bad comment state"}
	}
	c.CreatedAt, e = parseTimestamp(at)
	return c, e
}

const commentColumns = "id,review_id,path,line,severity,body,state,posted,created_at"
const reviewColumns = "id,repo_id,pr_number,status,error,created_at,agents_json"

func readReview(row scanner) (Review, error) {
	var v Review
	var pr int64
	var at, raw string
	e := row.Scan(&v.ID, &v.RepoID, &pr, &v.Status, &v.Error, &at, &raw)
	if e != nil {
		return v, e
	}
	v.PRNumber = uint64(pr)
	if !validStatus(v.Status) {
		return v, core.Error{Kind: core.Internal, Detail: "bad review status"}
	}
	v.CreatedAt, e = parseTimestamp(at)
	if e != nil {
		return v, e
	}
	v.Agents = decodeAgents(raw)
	v.Comments = []Comment{}
	for _, a := range v.Agents {
		if a.Fallback {
			x := true
			v.SummaryFallback = &x
			break
		}
	}
	return v, nil
}
func mapReadError(label string, e error) error {
	var c core.Error
	if errors.As(e, &c) {
		return e
	}
	return dbError(label, e)
}
func (r *Repository) CreateReview(ctx context.Context, repo string, pr uint64) (Review, error) {
	id := core.NewID()
	e := r.write(ctx, "create review", `INSERT INTO pr_reviews(id,repo_id,pr_number,status,created_at) VALUES(?,?,?,'running',?)`, id, repo, int64(pr), chronotime.Now().RFC3339())
	if e != nil {
		return Review{}, e
	}
	return r.GetReview(ctx, id)
}
func (r *Repository) SetStatus(ctx context.Context, id string, status ReviewStatus, detail *string) error {
	if !validStatus(status) {
		return core.Error{Kind: core.Invalid, Detail: "bad review status"}
	}
	return r.write(ctx, "set review status", `UPDATE pr_reviews SET status=?,error=? WHERE id=? AND(status!='cancelled' OR ?='running')`, status, detail, id, status)
}
func (r *Repository) TryBeginRerun(ctx context.Context, id string) (bool, error) {
	n, e := r.exec(ctx, "claim review rerun", `UPDATE pr_reviews SET status='running',error=NULL WHERE id=? AND status!='running' AND NOT EXISTS(SELECT 1 FROM json_each(CASE WHEN json_valid(agents_json) THEN agents_json ELSE '[]' END) WHERE CAST(key AS INTEGER)<json_array_length(agents_json)-1 AND json_extract(value,'$.status') IN('pending','running','waiting'))`, id)
	return n == 1, e
}
func (r *Repository) FailRunning(ctx context.Context, note string) (uint64, error) {
	n, e := r.exec(ctx, "fail running reviews", `UPDATE pr_reviews SET status='error',error=? WHERE status='running'`, note)
	return uint64(n), e
}
func (r *Repository) FailOrphanedAgents(ctx context.Context, note string) (uint64, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT id,agents_json FROM pr_reviews WHERE status!='running' AND EXISTS(SELECT 1 FROM json_each(CASE WHEN json_valid(agents_json) THEN agents_json ELSE '[]' END) WHERE json_extract(value,'$.status') IN('pending','running','waiting'))`)
	if e != nil {
		return 0, dbError("orphaned review agents", e)
	}
	type record struct{ id, raw string }
	records := []record{}
	for rows.Next() {
		var v record
		if e = rows.Scan(&v.id, &v.raw); e != nil {
			break
		}
		records = append(records, v)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return 0, dbError("orphaned review agents", e)
	}
	var n uint64
	for _, v := range records {
		for i, a := range decodeAgents(v.raw) {
			if a.Status == "pending" || a.Status == "running" || a.Status == "waiting" {
				a.Status = "error"
				a.Note = note
				if e = r.SetAgentAt(ctx, v.id, uint64(i), a); e != nil {
					return 0, e
				}
				n++
			}
		}
	}
	return n, nil
}
func (r *Repository) SetAgents(ctx context.Context, id string, a []AgentState) error {
	s, e := agentsJSON(a)
	if e != nil {
		return e
	}
	return r.write(ctx, "set agents", `UPDATE pr_reviews SET agents_json=? WHERE id=?`, s, id)
}
func (r *Repository) SetAgentAt(ctx context.Context, id string, i uint64, a AgentState) error {
	s, e := agentJSON(a)
	if e != nil {
		return e
	}
	return r.write(ctx, "set agent", `UPDATE pr_reviews SET agents_json=json_replace(agents_json,?,json(?)) WHERE id=?`, fmt.Sprintf("$[%d]", i), s, id)
}
func (r *Repository) ClaimAgentRetry(ctx context.Context, id string, i uint64, a AgentState) (bool, error) {
	s, e := agentJSON(a)
	if e != nil {
		return false, e
	}
	p := fmt.Sprintf("$[%d]", i)
	n, e := r.exec(ctx, "claim agent retry", `UPDATE pr_reviews SET agents_json=json_replace(agents_json,?,json(?)) WHERE id=? AND status!='running' AND json_extract(agents_json,?) IN('done','error','skipped')`, p, s, id, p+".status")
	return n == 1, e
}
func (r *Repository) ReviewStatus(ctx context.Context, id string) (ReviewStatus, error) {
	var s ReviewStatus
	e := r.store.Reader.QueryRowContext(ctx, `SELECT status FROM pr_reviews WHERE id=?`, id).Scan(&s)
	if e != nil {
		return "", dbError("review status", e)
	}
	if !validStatus(s) {
		return "", core.Error{Kind: core.Internal, Detail: "bad review status"}
	}
	return s, nil
}
func (r *Repository) ReviewAgents(ctx context.Context, id string) (ReviewStatus, []AgentState, error) {
	var s ReviewStatus
	var raw string
	e := r.store.Reader.QueryRowContext(ctx, `SELECT status,agents_json FROM pr_reviews WHERE id=?`, id).Scan(&s, &raw)
	if e != nil {
		return "", nil, dbError("review agents", e)
	}
	if !validStatus(s) {
		return "", nil, core.Error{Kind: core.Internal, Detail: "bad review status"}
	}
	return s, decodeAgents(raw), nil
}
func (r *Repository) ReviewHead(ctx context.Context, id string) (Review, error) {
	v, e := readReview(r.store.Reader.QueryRowContext(ctx, `SELECT `+reviewColumns+` FROM pr_reviews WHERE id=?`, id))
	return v, mapReadError("review", e)
}
func (r *Repository) GetReview(ctx context.Context, id string) (Review, error) {
	v, e := r.ReviewHead(ctx, id)
	if e != nil {
		return v, e
	}
	v.Comments, e = r.comments(ctx, id)
	return v, e
}
func (r *Repository) comments(ctx context.Context, id string) ([]Comment, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT `+commentColumns+` FROM pr_review_comments WHERE review_id=? ORDER BY created_at`, id)
	if e != nil {
		return nil, dbError("review comments", e)
	}
	defer rows.Close()
	out := []Comment{}
	for rows.Next() {
		v, e := readComment(rows)
		if e != nil {
			return nil, mapReadError("review comments", e)
		}
		out = append(out, v)
	}
	return out, dbError("review comments", rows.Err())
}
func (r *Repository) RecentHeadsInWorkspace(ctx context.Context, ws string, limit int64) ([]Review, error) {
	return r.reviews(ctx, "recent reviews", `SELECT r.id,r.repo_id,r.pr_number,r.status,r.error,r.created_at,r.agents_json FROM pr_reviews r JOIN repos gr ON gr.id=r.repo_id WHERE gr.workspace_id=? ORDER BY r.created_at DESC LIMIT ?`, false, ws, limit)
}
func (r *Repository) reviews(ctx context.Context, label, q string, comments bool, args ...any) ([]Review, error) {
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	out := []Review{}
	for rows.Next() {
		v, er := readReview(rows)
		if er != nil {
			rows.Close()
			return nil, mapReadError(label, er)
		}
		out = append(out, v)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, dbError(label, e)
	}
	if comments {
		for i := range out {
			out[i].Comments, e = r.comments(ctx, out[i].ID)
			if e != nil {
				return nil, e
			}
		}
	}
	return out, nil
}
func (r *Repository) LatestForPR(ctx context.Context, repo string, pr uint64) (*Review, error) {
	v, e := r.reviews(ctx, "latest review", `SELECT `+reviewColumns+` FROM pr_reviews WHERE repo_id=? AND pr_number=? ORDER BY created_at DESC LIMIT 1`, true, repo, int64(pr))
	if e != nil || len(v) == 0 {
		return nil, e
	}
	return &v[0], nil
}
func (r *Repository) ListForPR(ctx context.Context, repo string, pr int64) ([]Review, error) {
	return r.reviews(ctx, "list reviews for pr", `SELECT `+reviewColumns+` FROM pr_reviews WHERE repo_id=? AND pr_number=? ORDER BY created_at DESC`, true, repo, pr)
}
func (r *Repository) AddComment(ctx context.Context, id string, path *string, line *uint32, severity CommentSeverity, body string) (Comment, error) {
	if !validSeverity(severity) {
		return Comment{}, core.Error{Kind: core.Invalid, Detail: "bad severity"}
	}
	cid := core.NewID()
	e := r.write(ctx, "add review comment", `INSERT INTO pr_review_comments(id,review_id,path,line,severity,body,state,posted,created_at) VALUES(?,?,?,?,?,?,'draft',0,?)`, cid, id, path, line, severity, body, chronotime.Now().RFC3339())
	if e != nil {
		return Comment{}, e
	}
	return r.GetComment(ctx, cid)
}
func (r *Repository) GetComment(ctx context.Context, id string) (Comment, error) {
	v, e := readComment(r.store.Reader.QueryRowContext(ctx, `SELECT `+commentColumns+` FROM pr_review_comments WHERE id=?`, id))
	return v, mapReadError("review comment", e)
}
func (r *Repository) SetCommentState(ctx context.Context, id string, s CommentState, posted bool) (Comment, error) {
	if !validCommentState(s) {
		return Comment{}, core.Error{Kind: core.Invalid, Detail: "bad comment state"}
	}
	e := r.write(ctx, "set comment state", `UPDATE pr_review_comments SET state=?,posted=? WHERE id=?`, s, posted, id)
	if e != nil {
		return Comment{}, e
	}
	return r.GetComment(ctx, id)
}
func (r *Repository) DeleteDraftComments(ctx context.Context, id string) (uint64, error) {
	n, e := r.exec(ctx, "delete draft comments", `DELETE FROM pr_review_comments WHERE review_id=? AND state='draft' AND posted=0`, id)
	return uint64(n), e
}

var errEditGuard = errors.New("review edit guard")

func (r *Repository) EditUnpostedComment(ctx context.Context, id string, body *string, restore bool) (*Comment, error) {
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if restore {
			res, e := tx.ExecContext(ctx, `UPDATE pr_review_comments SET state='draft' WHERE id=? AND state='declined' AND posted=0`, id)
			if e != nil {
				return dbError("restore comment", e)
			}
			n, e := res.RowsAffected()
			if e != nil {
				return dbError("restore comment", e)
			}
			if n != 1 {
				return errEditGuard
			}
		}
		if body != nil {
			res, e := tx.ExecContext(ctx, `UPDATE pr_review_comments SET body=? WHERE id=? AND state='draft' AND posted=0`, *body, id)
			if e != nil {
				return dbError("edit comment body", e)
			}
			n, e := res.RowsAffected()
			if e != nil {
				return dbError("edit comment body", e)
			}
			if n != 1 {
				return errEditGuard
			}
		}
		return nil
	})
	if errors.Is(e, errEditGuard) {
		return nil, nil
	}
	if e != nil {
		return nil, mapReadError("edit comment", e)
	}
	v, e := r.GetComment(ctx, id)
	return &v, e
}
func (r *Repository) ClaimCommentPost(ctx context.Context, id string) (bool, error) {
	n, e := r.exec(ctx, "claim comment post", `UPDATE pr_review_comments SET posted=1 WHERE id=? AND posted=0`, id)
	return n == 1, e
}
func (r *Repository) ReleaseCommentPost(ctx context.Context, id string) error {
	return r.write(ctx, "release comment post", `UPDATE pr_review_comments SET posted=0 WHERE id=?`, id)
}
func (r *Repository) SetAgentPrompt(ctx context.Context, id string, i uint64, prompt string) error {
	return r.write(ctx, "set agent prompt", `INSERT INTO review_agent_prompts(review_id,agent_index,prompt) VALUES(?,?,?) ON CONFLICT(review_id,agent_index) DO UPDATE SET prompt=excluded.prompt`, id, int64(i), prompt)
}
func (r *Repository) GetAgentPrompt(ctx context.Context, id string, i uint64) (*string, error) {
	return r.optionalText(ctx, "get agent prompt", `SELECT prompt FROM review_agent_prompts WHERE review_id=? AND agent_index=?`, id, int64(i))
}
func (r *Repository) SetDiff(ctx context.Context, id, diff string) error {
	return r.write(ctx, "set review diff", `INSERT INTO review_diffs(review_id,diff) VALUES(?,?) ON CONFLICT(review_id) DO UPDATE SET diff=excluded.diff`, id, diff)
}
func (r *Repository) GetDiff(ctx context.Context, id string) (*string, error) {
	return r.optionalText(ctx, "get review diff", `SELECT diff FROM review_diffs WHERE review_id=?`, id)
}
func (r *Repository) optionalText(ctx context.Context, label, q string, args ...any) (*string, error) {
	var v string
	e := r.store.Reader.QueryRowContext(ctx, q, args...).Scan(&v)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError(label, e)
	}
	return &v, nil
}
func (r *Repository) SetRunContext(ctx context.Context, id string, c RunContext) error {
	return r.write(ctx, "set review run context", `INSERT INTO review_run_context(review_id,source_branch,cwd,head_sha) VALUES(?,?,?,?) ON CONFLICT(review_id) DO UPDATE SET source_branch=excluded.source_branch,cwd=excluded.cwd,head_sha=excluded.head_sha`, id, c.SourceBranch, c.Cwd, c.HeadSHA)
}
func (r *Repository) GetRunContext(ctx context.Context, id string) (*RunContext, error) {
	var v RunContext
	e := r.store.Reader.QueryRowContext(ctx, `SELECT source_branch,cwd,head_sha FROM review_run_context WHERE review_id=?`, id).Scan(&v.SourceBranch, &v.Cwd, &v.HeadSHA)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("get review run context", e)
	}
	return &v, nil
}
func (r *Repository) DeleteRunArtifacts(ctx context.Context, id string) error {
	if e := r.write(ctx, "delete agent prompts", `DELETE FROM review_agent_prompts WHERE review_id=?`, id); e != nil {
		return e
	}
	return r.write(ctx, "delete review diff", `DELETE FROM review_diffs WHERE review_id=?`, id)
}
