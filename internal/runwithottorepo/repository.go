package runwithottorepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"strings"
)

type Repository struct{ store *state.Store }

func NewRepository(store *state.Store) *Repository { return &Repository{store} }
func (r *Repository) UsesStore(store *state.Store) bool {
	return r != nil && store != nil && r.store == store
}
func repoError(label string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + err.Error()}
}

type scanner interface{ Scan(...any) error }

const runColumns = "id,workspace_id,title,source_kind,source_ref,source_url,goal,mode,provider,model,repo_id,repo_path,base_branch,branch,worktree_path,base_commit,status,error,origin_kind,origin_chat,origin_thread,origin_user,callback_url,goal_loop_id,review_id,proof_pack_id,proof_status,risk_score,findings_total,findings_blocking,pr_draft_json,pr_url,auto_open_pr,approval_decision,approved_by,approved_at,result_summary,context_summary,created_by,created_at,updated_at"

func scanRun(row scanner) (Run, error) {
	var m Run
	var created, updated string
	var auto int64
	err := row.Scan(&m.ID, &m.WorkspaceID, &m.Title, &m.SourceKind, &m.SourceRef, &m.SourceURL, &m.Goal, &m.Mode, &m.Provider, &m.Model, &m.RepoID, &m.RepoPath, &m.BaseBranch, &m.Branch, &m.WorktreePath, &m.BaseCommit, &m.Status, &m.Error, &m.OriginKind, &m.OriginChat, &m.OriginThread, &m.OriginUser, &m.CallbackURL, &m.GoalLoopID, &m.ReviewID, &m.ProofPackID, &m.ProofStatus, &m.RiskScore, &m.FindingsTotal, &m.FindingsBlocking, &m.PRDraftJSON, &m.PRURL, &auto, &m.ApprovalDecision, &m.ApprovedBy, &m.ApprovedAt, &m.ResultSummary, &m.ContextSummary, &m.CreatedBy, &created, &updated)
	if err != nil {
		return m, err
	}
	if !m.SourceKind.Valid() {
		return m, core.Error{Kind: core.Internal, Detail: "otto_runs: unparsable source_kind"}
	}
	if !m.OriginKind.Valid() {
		return m, core.Error{Kind: core.Internal, Detail: "otto_runs: unparsable origin_kind"}
	}
	if !m.Status.Valid() {
		return m, core.Error{Kind: core.Internal, Detail: "otto_runs: unparsable status"}
	}
	if !m.Mode.Valid() {
		m.Mode = SingleAgent
	}
	m.AutoOpenPR = auto != 0
	m.CreatedAt, err = parseTimestamp(created)
	if err != nil {
		return m, err
	}
	m.UpdatedAt, err = parseTimestamp(updated)
	return m, err
}
func (r *Repository) Get(ctx context.Context, id string) (Run, error) {
	m, err := scanRun(r.store.Reader.QueryRowContext(ctx, "SELECT "+runColumns+" FROM otto_runs WHERE id=?", id))
	if err != nil {
		var problem core.Error
		if errors.As(err, &problem) {
			return m, err
		}
		return m, repoError("run not found", err)
	}
	return m, nil
}
func (r *Repository) Create(ctx context.Context, n NewRun) (Run, error) {
	id := core.NewID()
	now := chronotime.Now().RFC3339()
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO otto_runs(id,workspace_id,title,source_kind,source_ref,source_url,goal,mode,provider,model,repo_id,status,origin_kind,origin_chat,origin_thread,origin_user,callback_url,auto_open_pr,context_summary,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,'queued',?,?,?,?,?,?,?,?,?,?)`, id, n.WorkspaceID, n.Title, n.SourceKind, n.SourceRef, n.SourceURL, n.Goal, n.Mode, n.Provider, n.Model, n.RepoID, n.OriginKind, n.OriginChat, n.OriginThread, n.OriginUser, n.CallbackURL, n.AutoOpenPR, n.ContextSummary, n.CreatedBy, now, now)
		if err != nil {
			return repoError("create run", err)
		}
		return nil
	})
	if err != nil {
		return Run{}, err
	}
	return r.Get(ctx, id)
}
func (r *Repository) SetFields(ctx context.Context, id string, p Patch) error {
	columns := []string{"title=COALESCE(?,title)", "goal=COALESCE(?,goal)", "source_url=COALESCE(?,source_url)", "repo_id=COALESCE(?,repo_id)", "repo_path=COALESCE(?,repo_path)", "base_branch=COALESCE(?,base_branch)", "branch=COALESCE(?,branch)", "worktree_path=COALESCE(?,worktree_path)", "base_commit=COALESCE(?,base_commit)", "goal_loop_id=COALESCE(?,goal_loop_id)", "review_id=COALESCE(?,review_id)", "proof_pack_id=COALESCE(?,proof_pack_id)", "proof_status=COALESCE(?,proof_status)", "risk_score=COALESCE(?,risk_score)", "findings_total=COALESCE(?,findings_total)", "findings_blocking=COALESCE(?,findings_blocking)", "pr_draft_json=COALESCE(?,pr_draft_json)", "pr_url=COALESCE(?,pr_url)", "approval_decision=COALESCE(?,approval_decision)", "approved_by=COALESCE(?,approved_by)", "approved_at=COALESCE(?,approved_at)", "result_summary=COALESCE(?,result_summary)", "context_summary=COALESCE(?,context_summary)"}
	args := []any{p.Title, p.Goal, p.SourceURL, p.RepoID, p.RepoPath, p.BaseBranch, p.Branch, p.WorktreePath, p.BaseCommit, p.GoalLoopID, p.ReviewID, p.ProofPackID, p.ProofStatus, p.RiskScore, p.FindingsTotal, p.FindingsBlocking, p.PRDraftJSON, p.PRURL, p.ApprovalDecision, p.ApprovedBy, p.ApprovedAt, p.ResultSummary, p.ContextSummary, chronotime.Now().RFC3339(), id}
	return r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE otto_runs SET "+strings.Join(columns, ",")+",updated_at=? WHERE id=?", args...)
		if err != nil {
			return repoError("update run fields", err)
		}
		return nil
	})
}
func (r *Repository) AddEvent(ctx context.Context, n NewEvent) (Event, error) {
	id := core.NewID()
	now := chronotime.Now()
	var detail any
	if n.Detail != nil {
		raw, err := orderedjson.Marshal(n.Detail)
		if err != nil {
			return Event{}, repoError("add run event", err)
		}
		detail = string(raw)
	}
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO otto_run_events(id,run_id,workspace_id,kind,status,message,detail_json,created_at) VALUES(?,?,?,?,?,?,?,?)", id, n.RunID, n.WorkspaceID, n.Kind, n.Status, n.Message, detail, now.RFC3339())
		if err != nil {
			return repoError("add run event", err)
		}
		return nil
	})
	if err != nil {
		return Event{}, err
	}
	return r.GetEvent(ctx, id)
}

func parseTimestamp(raw string) (chronotime.Time, error) {
	value, err := chronotime.ParseRFC3339(raw)
	if err != nil {
		return value, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %s", raw, err)}
	}
	return value, nil
}
func (r *Repository) GetEvent(ctx context.Context, id string) (Event, error) {
	event, err := scanEvent(r.store.Reader.QueryRowContext(ctx, "SELECT "+eventColumns+" FROM otto_run_events WHERE id=?", id))
	if err != nil {
		var p core.Error
		if errors.As(err, &p) {
			return event, err
		}
		return event, repoError("run event not found", err)
	}
	return event, nil
}
