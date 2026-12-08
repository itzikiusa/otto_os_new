package skillrepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	sm "otto/internal/skillmodel"
	"otto/internal/state"
)

type GoldenTasksRepo struct{ store *state.Store }

func NewGoldenTasks(s *state.Store) *GoldenTasksRepo { return &GoldenTasksRepo{store: s} }
func (r *GoldenTasksRepo) UsesStore(s *state.Store) bool {
	return r != nil && s != nil && r.store == s && s.Reader != nil && s.Writer != nil
}

const goldenColumns = `id,workspace_id,repo_key,name,prompt,skill,test_cmd,lint_cmd,build_cmd,rubric,tags_json,origin,source_eval_id,source_iter_id,enabled,created_by,created_at,updated_at`

func scanGolden(row evalScanner) (sm.GoldenTask, error) {
	var v sm.GoldenTask
	var tags string
	var enabled int64
	e := evalRepoScan(row, &v.ID, &v.WorkspaceID, &v.RepoKey, &v.Name, &v.Prompt, &v.Skill, &v.TestCmd, &v.LintCmd, &v.BuildCmd, &v.Rubric, evalFallbackText{&tags, "[]"}, &v.Origin, &v.SourceEvalID, &v.SourceIterID, &enabled, &v.CreatedBy, &v.CreatedAt, &v.UpdatedAt)
	if e != nil {
		return v, e
	}
	v.Tags = evalStringList(tags)
	v.Enabled = enabled != 0
	return v, nil
}
func (r *GoldenTasksRepo) Create(ctx context.Context, ws, repo string, input sm.GoldenTaskInput, origin string, sourceEval, sourceIter *string, createdBy string) (sm.GoldenTask, error) {
	id := core.NewID()
	now := chronotime.Now().RFC3339()
	tags, e := evalMarshal(input.Tags, "serialize golden tags")
	if e != nil {
		tags = "[]"
	}
	_, e = evalRepoExec(ctx, r.store, "create golden task", `INSERT INTO eval_golden_tasks(id,workspace_id,repo_key,name,prompt,skill,test_cmd,lint_cmd,build_cmd,rubric,tags_json,origin,source_eval_id,source_iter_id,enabled,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, ws, repo, input.Name, input.Prompt, input.Skill, input.TestCmd, input.LintCmd, input.BuildCmd, input.Rubric, tags, origin, sourceEval, sourceIter, input.Enabled, createdBy, now, now)
	if e != nil {
		return sm.GoldenTask{}, e
	}
	return r.Get(ctx, id)
}
func (r *GoldenTasksRepo) Get(ctx context.Context, id string) (sm.GoldenTask, error) {
	v, e := scanGolden(r.store.Reader.QueryRowContext(ctx, "SELECT "+goldenColumns+" FROM eval_golden_tasks WHERE id=?", id))
	return v, evalRepoError("golden task", e)
}
func (r *GoldenTasksRepo) List(ctx context.Context, ws string, repo *string) ([]sm.GoldenTask, error) {
	q := "SELECT " + goldenColumns + " FROM eval_golden_tasks WHERE workspace_id=?"
	args := []any{ws}
	if repo != nil {
		q += " AND repo_key=?"
		args = append(args, *repo)
	}
	return evalRepoRows(ctx, r.store.Reader, "list golden tasks", q+" ORDER BY created_at DESC", scanGolden, args...)
}
func (r *GoldenTasksRepo) Update(ctx context.Context, id string, input sm.GoldenTaskInput) (sm.GoldenTask, error) {
	tags, e := evalMarshal(input.Tags, "serialize golden tags")
	if e != nil {
		tags = "[]"
	}
	_, e = evalRepoExec(ctx, r.store, "update golden task", `UPDATE eval_golden_tasks SET name=?,prompt=?,skill=?,test_cmd=?,lint_cmd=?,build_cmd=?,rubric=?,tags_json=?,enabled=?,updated_at=? WHERE id=?`, input.Name, input.Prompt, input.Skill, input.TestCmd, input.LintCmd, input.BuildCmd, input.Rubric, tags, input.Enabled, chronotime.Now().RFC3339(), id)
	if e != nil {
		return sm.GoldenTask{}, e
	}
	return r.Get(ctx, id)
}
func (r *GoldenTasksRepo) Delete(ctx context.Context, id string) error {
	_, e := evalRepoExec(ctx, r.store, "delete golden task", "DELETE FROM eval_golden_tasks WHERE id=?", id)
	return e
}
func (r *GoldenTasksRepo) FindBySourceIter(ctx context.Context, id string) (*sm.GoldenTask, error) {
	v, e := scanGolden(r.store.Reader.QueryRowContext(ctx, "SELECT "+goldenColumns+" FROM eval_golden_tasks WHERE source_iter_id=? LIMIT 1", id))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, evalRepoError("find golden by source iter", e)
	}
	return &v, nil
}
