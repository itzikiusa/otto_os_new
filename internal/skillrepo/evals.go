package skillrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	sm "otto/internal/skillmodel"
	"otto/internal/state"
	"strings"
)

type EvalsRepo struct{ store *state.Store }

func NewEvals(s *state.Store) *EvalsRepo { return &EvalsRepo{store: s} }
func (r *EvalsRepo) UsesStore(s *state.Store) bool {
	return r != nil && s != nil && r.store == s && s.Reader != nil && s.Writer != nil
}
func (r *EvalsRepo) CreateEval(ctx context.Context, ws, skill, task, cli string, n uint32, config any) (sm.SkillEval, error) {
	return r.CreateEvalEx(ctx, ws, skill, task, cli, n, config, "generate", nil, nil, nil)
}
func (r *EvalsRepo) CreateEvalEx(ctx context.Context, ws, skill, task, cli string, n uint32, config any, mode string, golden, matrix *string, dims *[3]string) (sm.SkillEval, error) {
	id := core.NewID()
	raw, e := orderedjson.Marshal(config)
	if e != nil {
		raw = []byte("{}")
	}
	var p, s, pr *string
	if dims != nil {
		p, s, pr = &dims[0], &dims[1], &dims[2]
	}
	_, e = evalRepoExec(ctx, r.store, "create skill eval", evalSQLCreateEvalEx0, id, ws, skill, task, cli, int64(n), string(raw), mode, golden, matrix, p, s, pr, chronotime.Now().RFC3339())
	if e != nil {
		return sm.SkillEval{}, e
	}
	return r.GetEval(ctx, id)
}

// These are deliberately separate writes, matching the source deletion order.
func (r *EvalsRepo) Delete(ctx context.Context, id string) error {
	if _, e := evalRepoExec(ctx, r.store, "delete skill eval iterations", evalSQLDelete0, id); e != nil {
		return e
	}
	_, e := evalRepoExec(ctx, r.store, "delete skill eval", evalSQLDelete1, id)
	return e
}
func (r *EvalsRepo) CancelRunning(ctx context.Context, id, reason string) (bool, error) {
	n, e := evalRepoExec(ctx, r.store, "cancel skill eval", evalSQLCancelRunning0, reason, id)
	return n == 1, e
}
func (r *EvalsRepo) SetStatus(ctx context.Context, id string, status sm.SkillEvalStatus, reason *string) error {
	_, e := evalRepoExec(ctx, r.store, "set skill eval status", evalSQLSetStatus0, string(status), reason, id)
	return e
}
func (r *EvalsRepo) FinishRunning(ctx context.Context, id string, status sm.SkillEvalStatus, reason *string) (bool, error) {
	n, e := evalRepoExec(ctx, r.store, "finish skill eval", evalSQLFinishRunning0, string(status), reason, id)
	return n == 1, e
}

var evalRetryNotAdmitted = errors.New("validation retry not admitted")

func (r *EvalsRepo) BeginValidationRetry(ctx context.Context, id, it string, index uint64, agent sm.EvalValidationState) (bool, error) {
	raw, e := evalMarshal(agent, "serialize retry agent")
	if e != nil {
		return false, e
	}
	path := fmt.Sprintf("$[%d]", index)
	phase := "begin validation retry"
	e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		n, e := evalTxExec(ctx, tx, "admit validation retry", evalSQLBeginValidationRetry0, id, it, id, path)
		if e != nil {
			return e
		}
		if n == 0 {
			return evalRetryNotAdmitted
		}
		if _, e = evalTxExec(ctx, tx, "invalidate retried score", evalSQLBeginValidationRetry1, path, raw, it, id); e != nil {
			return e
		}
		phase = "commit validation retry"
		return nil
	})
	if errors.Is(e, evalRetryNotAdmitted) {
		return false, nil
	}
	return e == nil, evalRepoError(phase, e)
}
func (r *EvalsRepo) SetSummary(ctx context.Context, id, summary string, best *uint32, score *float64) error {
	_, e := evalRepoExec(ctx, r.store, "set skill eval summary", evalSQLSetSummary0, summary, evalBindU32(best), score, id)
	return e
}
func evalBindU32(p *uint32) any {
	if p == nil {
		return nil
	}
	return int64(*p)
}
func (r *EvalsRepo) SetScoredSummary(ctx context.Context, id, summary string, best uint32, score float64, composite *float64) error {
	_, e := evalRepoExec(ctx, r.store, "set scored summary", evalSQLSetScoredSummary0, summary, int64(best), score, composite, id)
	return e
}
func (r *EvalsRepo) FailRunning(ctx context.Context, reason string) (uint64, error) {
	n, e := evalRepoExec(ctx, r.store, "fail running skill evals", evalSQLFailRunning0, reason)
	return uint64(n), e
}
func (r *EvalsRepo) AddIteration(ctx context.Context, id string, iter uint32, base *uint32, name, before, provider string, agents []sm.EvalValidationState) (sm.EvalIteration, error) {
	raw, e := evalMarshal(agents, "serialize eval agents")
	if e != nil {
		return sm.EvalIteration{}, e
	}
	it := core.NewID()
	_, e = evalRepoExec(ctx, r.store, "add skill eval iteration", evalSQLAddIteration0, it, id, int64(iter), evalBindU32(base), name, before, provider, raw, chronotime.Now().RFC3339())
	if e != nil {
		return sm.EvalIteration{}, e
	}
	return r.GetIteration(ctx, it)
}
func (r *EvalsRepo) SetIterAgents(ctx context.Context, it string, agents []sm.EvalValidationState) error {
	raw, e := evalMarshal(agents, "serialize eval agents")
	if e != nil {
		return e
	}
	_, e = evalRepoExec(ctx, r.store, "set eval agents", evalSQLSetIterAgents0, raw, it)
	return e
}
func (r *EvalsRepo) SetIterAgentAt(ctx context.Context, it string, index uint64, agent sm.EvalValidationState) error {
	raw, e := evalMarshal(agent, "serialize eval agent")
	if e != nil {
		return e
	}
	_, e = evalRepoExec(ctx, r.store, "set eval agent", evalSQLSetIterAgentAt0, fmt.Sprintf("$[%d]", index), raw, it)
	return e
}
func (r *EvalsRepo) SetIterStatus(ctx context.Context, it, status, note string) error {
	_, e := evalRepoExec(ctx, r.store, "set eval iteration status", evalSQLSetIterStatus0, status, note, it)
	return e
}
func (r *EvalsRepo) SetIterImpl(ctx context.Context, it string, session *string, summary string, path *string) error {
	_, e := evalRepoExec(ctx, r.store, "set eval iteration impl", evalSQLSetIterImpl0, session, summary, path, it)
	return e
}
func (r *EvalsRepo) SetIterScore(ctx context.Context, it string, score float64) error {
	_, e := evalRepoExec(ctx, r.store, "set eval iteration score", evalSQLSetIterScore0, score, it)
	return e
}
func (r *EvalsRepo) SetIterImprovement(ctx context.Context, it string, after *string, summary, diff string) error {
	_, e := evalRepoExec(ctx, r.store, "set eval iteration improvement", evalSQLSetIterImprovement0, after, summary, diff, it)
	return e
}
func (r *EvalsRepo) SetIterScoring(ctx context.Context, it string, score sm.EvalScore, pack *string) error {
	raw, e := evalMarshal(score, "serialize eval scoring")
	if e != nil {
		return e
	}
	_, e = evalRepoExec(ctx, r.store, "set eval iteration scoring", evalSQLSetIterScoring0, raw, pack, it)
	return e
}
func (r *EvalsRepo) BeginHumanRating(ctx context.Context, id, it string, pending sm.EvalScore) error {
	raw, e := evalMarshal(pending, "serialize pending rating")
	if e != nil {
		return e
	}
	return evalRepoTx(ctx, r.store, "begin human rating", "commit human rating", func(tx *sql.Tx) error {
		n, e := evalTxExec(ctx, tx, "save human rating", evalSQLBeginHumanRating0, pending.Human.Rating, pending.Human.Note, pending.Human.Rater, raw, it, id)
		if e != nil {
			return e
		}
		if n != 1 {
			return core.Error{Kind: core.NotFound, Detail: "iteration"}
		}
		_, e = evalTxExec(ctx, tx, "invalidate rated score", evalSQLBeginHumanRating1, id)
		return e
	})
}
func evalFloatOrder(v float64) uint64 {
	b := math.Float64bits(v)
	if b>>63 != 0 {
		return ^b
	}
	return b | 1<<63
}
func (r *EvalsRepo) PublishIterScoring(ctx context.Context, id, it string, score sm.EvalScore, pack string, badge *float64, reason string) error {
	raw, e := evalMarshal(score, "serialize eval scoring")
	if e != nil {
		return e
	}
	return evalRepoTx(ctx, r.store, "begin score publication", "commit score publication", func(tx *sql.Tx) error {
		n, e := evalTxExec(ctx, tx, "publish iteration score", evalSQLPublishIterScoring0, raw, pack, badge, it, id)
		if e != nil {
			return e
		}
		if n != 1 {
			return core.Error{Kind: core.NotFound, Detail: "iteration"}
		}
		type candidate struct {
			iter  int64
			score sm.EvalScore
			valid bool
		}
		rows, e := evalRepoRows(ctx, tx, "select published scores", evalSQLPublishIterScoring1, func(row evalScanner) (candidate, error) {
			var v candidate
			var raw string
			e := evalRepoScan(row, &v.iter, &raw)
			if e != nil {
				return v, e
			}
			v.valid = json.Unmarshal([]byte(raw), &v.score) == nil && v.score.ProofStatus != "pending"
			return v, nil
		}, id)
		if e != nil {
			return e
		}
		var best candidate
		for _, v := range rows {
			if v.valid && (!best.valid || evalFloatOrder(v.score.Composite) > evalFloatOrder(best.score.Composite) || (evalFloatOrder(v.score.Composite) == evalFloatOrder(best.score.Composite) && v.iter > best.iter)) {
				best = v
			}
		}
		if !best.valid {
			return core.Error{Kind: core.Internal, Detail: "published score unavailable"}
		}
		_, e = evalTxExec(ctx, tx, "publish score headline", evalSQLPublishIterScoring2, fmt.Sprintf("%s · best score %.0f", reason, best.score.Composite), best.iter, best.score.Composite, best.score.Composite, id)
		return e
	})
}
func (r *EvalsRepo) SetIterHuman(ctx context.Context, it string, rating uint8, note, rater string) error {
	if rating > 5 {
		rating = 5
	}
	_, e := evalRepoExec(ctx, r.store, "set eval iteration human rating", evalSQLSetIterHuman0, rating, note, rater, it)
	return e
}
func (r *EvalsRepo) SetEvalComposite(ctx context.Context, id string, n float64) error {
	_, e := evalRepoExec(ctx, r.store, "set eval composite", evalSQLSetEvalComposite0, n, id)
	return e
}
func (r *EvalsRepo) SetPromoted(ctx context.Context, id, by string) error {
	n, e := evalRepoExec(ctx, r.store, "set eval promoted", evalSQLSetPromoted0, chronotime.Now().RFC3339(), by, id)
	if e == nil && n == 0 {
		return core.Error{Kind: core.NotFound, Detail: "skill evaluation " + id}
	}
	return e
}
func (r *EvalsRepo) GetIteration(ctx context.Context, id string) (sm.EvalIteration, error) {
	v, e := scanEvalIteration(r.store.Reader.QueryRowContext(ctx, "SELECT "+evalIterationColumns+" FROM skill_eval_iterations WHERE id=?", id))
	return v, evalRepoError("skill eval iteration", e)
}
func (r *EvalsRepo) attachIterations(ctx context.Context, v *sm.SkillEval) error {
	a, e := evalRepoRows(ctx, r.store.Reader, "skill eval iterations", "SELECT "+evalIterationColumns+" FROM skill_eval_iterations WHERE eval_id=? ORDER BY iter", scanEvalIteration, v.ID)
	if e == nil {
		v.Iterations = a
	}
	return e
}
func (r *EvalsRepo) GetEval(ctx context.Context, id string) (sm.SkillEval, error) {
	v, e := scanEval(r.store.Reader.QueryRowContext(ctx, "SELECT "+evalColumns+" FROM skill_evals WHERE id=?", id))
	if e != nil {
		return v, evalRepoError("skill eval", e)
	}
	e = r.attachIterations(ctx, &v)
	return v, e
}
func (r *EvalsRepo) ListForMatrix(ctx context.Context, id string) ([]sm.SkillEval, error) {
	a, e := evalRepoRows(ctx, r.store.Reader, "list matrix evals", strings.Replace(evalSQLListForMatrix0, "*", evalColumns, 1), scanEval, id)
	if e != nil {
		return nil, e
	}
	for i := range a {
		if e = r.attachIterations(ctx, &a[i]); e != nil {
			return nil, e
		}
	}
	return a, nil
}
func (r *EvalsRepo) ListForWorkspace(ctx context.Context, id string) ([]sm.SkillEval, error) {
	a, e := evalRepoRows(ctx, r.store.Reader, "list skill evals", strings.Replace(evalSQLListForWorkspace0, "*", evalColumns, 1), scanEval, id)
	if e != nil {
		return nil, e
	}
	cols := strings.Split(evalIterationColumns, ",")
	for i := range cols {
		cols[i] = "i." + cols[i]
	}
	all, e := evalRepoRows(ctx, r.store.Reader, "skill eval iterations", strings.Replace(evalSQLListForWorkspace1, "i.*", strings.Join(cols, ","), 1), scanEvalIteration, id)
	if e != nil {
		return nil, e
	}
	byID := map[string]int{}
	for i := range a {
		byID[a[i].ID] = i
	}
	for _, it := range all {
		if i, ok := byID[it.EvalID]; ok {
			a[i].Iterations = append(a[i].Iterations, it)
		}
	}
	return a, nil
}
func (r *EvalsRepo) ListSummaries(ctx context.Context, ws string, skill *string, limit uint32, cursor *string) (sm.SkillEvalSummaryPage, error) {
	out := sm.SkillEvalSummaryPage{Items: []sm.SkillEvalSummary{}}
	if limit < 1 {
		limit = 1
	}
	if limit > 1000 {
		limit = 1000
	}
	var at, id *string
	if cursor != nil {
		a, b, ok := strings.Cut(*cursor, "|")
		if ok {
			at, id = &a, &b
		}
	}
	rows, e := evalRepoRows(ctx, r.store.Reader, "list skill eval summaries", evalSQLListSummaries0, scanEvalSummary, ws, skill, at, id, int64(limit)+1)
	if e != nil {
		return out, e
	}
	more := len(rows) > int(limit)
	for i, v := range rows {
		if i >= int(limit) {
			break
		}
		out.Items = append(out.Items, v.value)
		if more {
			s := v.createdRaw + "|" + v.value.ID
			out.NextCursor = &s
		}
	}
	return out, nil
}
