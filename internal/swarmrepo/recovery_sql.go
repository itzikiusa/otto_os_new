package swarmrepo

// Exact SQL expressions from pinned otto-state/src/swarm.rs; source semantics
// (including latest rowid and JSON predicates) remain inside SQLite.

const pendingResultsSQL = `SELECT r.* FROM swarm_runs r JOIN swarm_tasks t ON t.id = r.task_id
             WHERE t.swarm_id = ? AND t.status IN ('in_progress','in_review')
               AND r.id = (SELECT latest.id FROM swarm_runs latest WHERE latest.task_id = t.id
                           ORDER BY latest.enqueued_at DESC, latest.rowid DESC LIMIT 1)
               AND r.status = 'done' AND r.kind IN ('task','planning')
               AND json_valid(r.result_json)
               AND json_extract(r.result_json, '$.status') IN ('done','blocked','needs_review','in_progress')
               AND COALESCE(json_extract(r.result_json, '$._routing_complete'), 0) = 0`

const refundInterruptedSQL = `UPDATE swarm_tasks SET attempts = MAX(attempts - 1, 0), updated_at = ?
             WHERE id IN (SELECT task_id FROM swarm_runs
                          WHERE task_id IS NOT NULL
                            AND kind IN ('task','planning')
                            AND status IN ('queued','running','waiting'))`

const stopInterruptedSQL = `UPDATE swarm_runs SET status = 'stopped', error = ?, finished_at = ?
             WHERE status IN ('queued','running','waiting')`

const resetStrandedSQL = `UPDATE swarm_tasks SET status = 'todo', updated_at = ?
             WHERE status = 'in_progress'
               AND NOT EXISTS (SELECT 1 FROM swarm_runs r
                               WHERE r.task_id = swarm_tasks.id
                                 AND r.status IN ('queued','running','waiting'))
               AND NOT EXISTS (SELECT 1 FROM swarm_tasks c
                               WHERE c.parent_task_id = swarm_tasks.id
                                 AND c.status NOT IN ('done','cancelled'))
               AND NOT EXISTS (SELECT 1 FROM swarm_runs r
                               WHERE r.id = (SELECT latest.id FROM swarm_runs latest
                                             WHERE latest.task_id = swarm_tasks.id
                                             ORDER BY latest.enqueued_at DESC, latest.rowid DESC LIMIT 1)
                                 AND r.status = 'done' AND r.kind IN ('task','planning')
                                 AND json_valid(r.result_json)
                                 AND json_extract(r.result_json, '$.status') IN ('done','blocked','needs_review','in_progress')
                                 AND COALESCE(json_extract(r.result_json, '$._routing_complete'), 0) = 0)`
