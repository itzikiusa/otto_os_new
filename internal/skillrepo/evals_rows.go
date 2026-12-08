package skillrepo

import (
	"encoding/json"
	"otto/internal/core"
	"otto/internal/orderedjson"
	sm "otto/internal/skillmodel"
)

const evalColumns = `id,workspace_id,source_skill,task,impl_cli,target_iterations,status,error,summary,best_iteration,best_score,config_json,mode,golden_task_id,matrix_id,dim_provider,dim_skill,dim_prompt,composite_score,promoted,promoted_at,promoted_by,created_at`
const evalIterationColumns = `id,eval_id,iter,base_iter,skill_name,skill_before,skill_after,impl_provider,impl_session_id,impl_summary,worktree_path,status,note,score,agents_json,improvement_summary,skill_diff,scoring_json,proof_pack_id,human_rating,human_note,human_rater,created_at`

func evalU32(v *int64) *uint32 {
	if v == nil {
		return nil
	}
	out := uint32(*v)
	return &out
}
func scanEval(row evalScanner) (sm.SkillEval, error) {
	var v sm.SkillEval
	var target int64
	var best *int64
	var status, config, created string
	var promoted int64
	e := evalRepoScan(row, &v.ID, &v.WorkspaceID, &v.SourceSkill, &v.Task, &v.ImplCLI, &target, &status, &v.Error, &v.Summary, &best, &v.BestScore, evalFallbackText{&config, ""}, evalFallbackText{&v.Mode, "generate"}, evalFallbackOptText{&v.GoldenTaskID}, evalFallbackOptText{&v.MatrixID}, evalFallbackOptText{&v.DimProvider}, evalFallbackOptText{&v.DimSkill}, evalFallbackOptText{&v.DimPrompt}, evalFallbackOptFloat{&v.CompositeScore}, evalFallbackInt{&promoted}, evalFallbackOptText{&v.PromotedAt}, evalFallbackOptText{&v.PromotedBy}, &created)
	if e != nil {
		return v, e
	}
	var ok bool
	v.Status, ok = sm.ParseSkillEvalStatus(status)
	if !ok {
		return v, core.Error{Kind: core.Internal, Detail: "bad skill eval status"}
	}
	v.TargetIterations = uint32(target)
	v.BestIteration = evalU32(best)
	v.Iterations = []sm.EvalIteration{}
	v.Config, _ = orderedjson.Decode([]byte(config))
	v.Promoted = promoted != 0
	v.CreatedAt, e = evalTimestamp(created)
	return v, e
}
func scanEvalIteration(row evalScanner) (sm.EvalIteration, error) {
	var v sm.EvalIteration
	var iter int64
	var base, rating *int64
	var agents, created string
	var scoring *string
	e := evalRepoScan(row, &v.ID, &v.EvalID, &iter, &base, &v.SkillName, &v.SkillBefore, &v.SkillAfter, &v.ImplProvider, &v.ImplSessionID, &v.ImplSummary, &v.WorktreePath, &v.Status, &v.Note, &v.Score, evalFallbackText{&agents, ""}, &v.ImprovementSummary, &v.SkillDiff, evalFallbackOptText{&scoring}, evalFallbackOptText{&v.ProofPackID}, evalFallbackOptInt{&rating}, evalFallbackText{&v.HumanNote, ""}, evalFallbackText{&v.HumanRater, ""}, &created)
	if e != nil {
		return v, e
	}
	v.Iter = uint32(iter)
	v.BaseIter = evalU32(base)
	v.Agents = []sm.EvalValidationState{}
	if e = json.Unmarshal([]byte(agents), &v.Agents); e != nil || v.Agents == nil {
		v.Agents = []sm.EvalValidationState{}
	}
	if scoring != nil {
		var score sm.EvalScore
		if json.Unmarshal([]byte(*scoring), &score) == nil {
			v.Scoring = &score
		}
	}
	if rating != nil {
		n := *rating
		if n < 0 {
			n = 0
		}
		if n > 5 {
			n = 5
		}
		v.HumanRating = new(uint8)
		*v.HumanRating = uint8(n)
	}
	v.CreatedAt, e = evalTimestamp(created)
	return v, e
}

type evalSummaryRow struct {
	value      sm.SkillEvalSummary
	createdRaw string
}

func scanEvalSummary(row evalScanner) (evalSummaryRow, error) {
	var out evalSummaryRow
	v := &out.value
	var target, count, promoted int64
	var best *int64
	var status string
	e := evalRepoScan(row, &v.ID, &v.WorkspaceID, &v.SourceSkill, &v.Task, &v.ImplCLI, &target, &status, &v.Error, &v.Summary, &best, &v.BestScore, evalFallbackText{&v.Mode, "generate"}, evalFallbackOptText{&v.GoldenTaskID}, evalFallbackOptText{&v.MatrixID}, evalFallbackOptText{&v.DimProvider}, evalFallbackOptText{&v.DimSkill}, evalFallbackOptText{&v.DimPrompt}, evalFallbackOptFloat{&v.CompositeScore}, evalFallbackInt{&promoted}, &out.createdRaw, &count)
	if e != nil {
		return out, e
	}
	var ok bool
	v.Status, ok = sm.ParseSkillEvalStatus(status)
	if !ok {
		return out, core.Error{Kind: core.Internal, Detail: "bad skill eval status"}
	}
	v.TargetIterations = uint32(target)
	v.IterationCount = uint32(count)
	v.BestIteration = evalU32(best)
	v.Promoted = promoted != 0
	v.CreatedAt, e = evalTimestamp(out.createdRaw)
	return out, e
}
