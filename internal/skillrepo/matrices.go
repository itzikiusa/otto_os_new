package skillrepo

import (
	"context"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/core"
	sm "otto/internal/skillmodel"
	"otto/internal/state"
)

type MatricesRepo struct{ store *state.Store }

func NewMatrices(s *state.Store) *MatricesRepo { return &MatricesRepo{store: s} }
func (r *MatricesRepo) UsesStore(s *state.Store) bool {
	return r != nil && s != nil && r.store == s && s.Reader != nil && s.Writer != nil
}

const matrixColumns = `id,workspace_id,name,status,repo_key,mode,providers_json,skills_json,prompts_json,created_at`

func scanMatrix(row evalScanner) (sm.EvalMatrix, error) {
	var v sm.EvalMatrix
	var providers, skills, prompts string
	e := evalRepoScan(row, &v.ID, &v.WorkspaceID, &v.Name, &v.Status, &v.RepoKey, &v.Mode, evalFallbackText{&providers, "[]"}, evalFallbackText{&skills, "[]"}, evalFallbackText{&prompts, "[]"}, &v.CreatedAt)
	if e != nil {
		return v, e
	}
	v.Providers = evalStringList(providers)
	v.Skills = evalStringList(skills)
	v.Prompts = []sm.MatrixPrompt{}
	if e = json.Unmarshal([]byte(prompts), &v.Prompts); e != nil || v.Prompts == nil {
		v.Prompts = []sm.MatrixPrompt{}
	}
	v.Cells = []sm.MatrixCell{}
	return v, nil
}
func (r *MatricesRepo) Create(ctx context.Context, ws, name, mode, repo string, providers, skills []string, prompts []sm.MatrixPrompt, createdBy string) (sm.EvalMatrix, error) {
	id := core.NewID()
	now := chronotime.Now().RFC3339()
	ps, e := evalMarshal(providers, "serialize matrix providers")
	if e != nil {
		ps = "[]"
	}
	ss, e := evalMarshal(skills, "serialize matrix skills")
	if e != nil {
		ss = "[]"
	}
	prs, e := evalMarshal(prompts, "serialize matrix prompts")
	if e != nil {
		return sm.EvalMatrix{}, e
	}
	_, e = evalRepoExec(ctx, r.store, "create matrix", `INSERT INTO eval_matrices(id,workspace_id,name,status,repo_key,mode,providers_json,skills_json,prompts_json,created_by,created_at) VALUES(?,?,?,'running',?,?,?,?,?,?,?)`, id, ws, name, repo, mode, ps, ss, prs, createdBy, now)
	if e != nil {
		return sm.EvalMatrix{}, e
	}
	return r.Get(ctx, id)
}
func (r *MatricesRepo) Get(ctx context.Context, id string) (sm.EvalMatrix, error) {
	v, e := scanMatrix(r.store.Reader.QueryRowContext(ctx, "SELECT "+matrixColumns+" FROM eval_matrices WHERE id=?", id))
	return v, evalRepoError("matrix", e)
}
func (r *MatricesRepo) List(ctx context.Context, ws string) ([]sm.EvalMatrix, error) {
	return evalRepoRows(ctx, r.store.Reader, "list matrices", "SELECT "+matrixColumns+" FROM eval_matrices WHERE workspace_id=? ORDER BY created_at DESC", scanMatrix, ws)
}
func (r *MatricesRepo) SetStatus(ctx context.Context, id, status string) error {
	_, e := evalRepoExec(ctx, r.store, "set matrix status", "UPDATE eval_matrices SET status=? WHERE id=?", status, id)
	return e
}
