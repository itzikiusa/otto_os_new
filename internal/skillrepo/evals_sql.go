package skillrepo

// SQL kept verbatim from pinned otto-state skill_evals.rs. Explicit row
// projections are substituted only at read sites; predicates remain unchanged.

const evalSQLCreateEvalEx0 = `INSERT INTO skill_evals
                (id, workspace_id, source_skill, task, impl_cli, target_iterations, status,
                 config_json, mode, golden_task_id, matrix_id, dim_provider, dim_skill, dim_prompt, created_at)
             VALUES (?, ?, ?, ?, ?, ?, 'running', ?, ?, ?, ?, ?, ?, ?, ?)`

const evalSQLDelete0 = `DELETE FROM skill_eval_iterations WHERE eval_id = ?`

const evalSQLDelete1 = `DELETE FROM skill_evals WHERE id = ?`

const evalSQLCancelRunning0 = `UPDATE skill_evals SET status = 'cancelled', error = ? WHERE id = ? AND status = 'running'`

const evalSQLSetStatus0 = `UPDATE skill_evals SET status = ?, error = ? WHERE id = ?`

const evalSQLFinishRunning0 = `UPDATE skill_evals SET status = ?, error = ? WHERE id = ? AND status = 'running'`

const evalSQLBeginValidationRetry0 = `UPDATE skill_evals SET status = 'running', error = NULL, composite_score = NULL, best_score = NULL, best_iteration = NULL WHERE id = ? AND status IN ('done', 'error') AND EXISTS (SELECT 1 FROM skill_eval_iterations WHERE id = ? AND eval_id = ? AND json_type(agents_json, ?) = 'object')`

const evalSQLBeginValidationRetry1 = `UPDATE skill_eval_iterations SET agents_json = json_replace(agents_json, ?, json(?)), scoring_json = json_set(scoring_json, '$.proof_status', 'pending', '$.done_score', 0), score = 0, status = 'validating' WHERE id = ? AND eval_id = ?`

const evalSQLSetSummary0 = `UPDATE skill_evals SET summary = ?, best_iteration = ?, best_score = ? WHERE id = ?`

const evalSQLSetScoredSummary0 = `UPDATE skill_evals SET summary = ?, best_iteration = ?, best_score = ?, composite_score = ? WHERE id = ?`

const evalSQLFailRunning0 = `UPDATE skill_evals SET status = 'error', error = ? WHERE status = 'running'`

const evalSQLAddIteration0 = `INSERT INTO skill_eval_iterations
                (id, eval_id, iter, base_iter, skill_name, skill_before, impl_provider,
                 status, agents_json, created_at)
             VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?)`

const evalSQLSetIterAgents0 = `UPDATE skill_eval_iterations SET agents_json = ? WHERE id = ?`

const evalSQLSetIterAgentAt0 = `UPDATE skill_eval_iterations SET agents_json = json_replace(agents_json, ?, json(?)) WHERE id = ?`

const evalSQLSetIterStatus0 = `UPDATE skill_eval_iterations SET status = ?, note = ? WHERE id = ?`

const evalSQLSetIterImpl0 = `UPDATE skill_eval_iterations
                SET impl_session_id = ?, impl_summary = ?, worktree_path = ? WHERE id = ?`

const evalSQLSetIterScore0 = `UPDATE skill_eval_iterations SET score = ? WHERE id = ?`

const evalSQLSetIterImprovement0 = `UPDATE skill_eval_iterations
                SET skill_after = ?, improvement_summary = ?, skill_diff = ? WHERE id = ?`

const evalSQLSetIterScoring0 = `UPDATE skill_eval_iterations SET scoring_json = ?, proof_pack_id = ? WHERE id = ?`

const evalSQLBeginHumanRating0 = `UPDATE skill_eval_iterations SET human_rating = ?, human_note = ?, human_rater = ?, scoring_json = ? WHERE id = ? AND eval_id = ?`

const evalSQLBeginHumanRating1 = `UPDATE skill_evals SET composite_score = NULL, best_score = NULL, best_iteration = NULL WHERE id = ?`

const evalSQLPublishIterScoring0 = `UPDATE skill_eval_iterations SET scoring_json = ?, proof_pack_id = ?, score = COALESCE(?, score) WHERE id = ? AND eval_id = ?`

const evalSQLPublishIterScoring1 = `SELECT iter, scoring_json FROM skill_eval_iterations WHERE eval_id = ? AND scoring_json IS NOT NULL`

const evalSQLPublishIterScoring2 = `UPDATE skill_evals SET summary = ?, best_iteration = ?, best_score = ?, composite_score = ? WHERE id = ?`

const evalSQLSetIterHuman0 = `UPDATE skill_eval_iterations SET human_rating = ?, human_note = ?, human_rater = ? WHERE id = ?`

const evalSQLSetEvalComposite0 = `UPDATE skill_evals SET composite_score = ? WHERE id = ?`

const evalSQLSetPromoted0 = `UPDATE skill_evals SET promoted = 1, promoted_at = ?, promoted_by = ? WHERE id = ?`

const evalSQLListForMatrix0 = `SELECT * FROM skill_evals WHERE matrix_id = ? ORDER BY created_at`

const evalSQLGetIteration0 = `SELECT * FROM skill_eval_iterations WHERE id = ?`

const evalSQLGetEval0 = `SELECT * FROM skill_evals WHERE id = ?`

const evalSQLListForWorkspace0 = `SELECT * FROM skill_evals WHERE workspace_id = ? ORDER BY created_at DESC`

const evalSQLListForWorkspace1 = `SELECT i.* FROM skill_eval_iterations i JOIN skill_evals e ON e.id = i.eval_id WHERE e.workspace_id = ? ORDER BY i.eval_id, i.iter`

const evalSQLListSummaries0 = `SELECT e.id, e.workspace_id, e.source_skill, e.task, e.impl_cli, e.target_iterations, e.status, e.error, e.summary, e.best_iteration, e.best_score, e.mode, e.golden_task_id, e.matrix_id, e.dim_provider, e.dim_skill, e.dim_prompt, e.composite_score, e.promoted, e.created_at, (SELECT COUNT(*) FROM skill_eval_iterations i WHERE i.eval_id = e.id) AS iteration_count FROM skill_evals e WHERE e.workspace_id = ?1 AND (?2 IS NULL OR e.source_skill = ?2 OR e.dim_skill = ?2) AND (?3 IS NULL OR e.created_at < ?3 OR (e.created_at = ?3 AND e.id < ?4)) ORDER BY e.created_at DESC, e.id DESC LIMIT ?5`
