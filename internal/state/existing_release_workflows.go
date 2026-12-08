package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrSelectedReleaseWorkflowUnresolved reports that the active definition
// could not be resolved for selected writable admission.
var ErrSelectedReleaseWorkflowUnresolved = errors.New("state: active workflow definition could not be qualified for selected writable release")

// SelectedReleaseWorkflow is an active run's resolved definition from the
// already qualified immutable release database. A nil pin selects the current
// workflow definition. A missing non-nil pin never falls back to it.
type SelectedReleaseWorkflow struct {
	RunID, WorkspaceID, WorkflowID, Status string
	PinnedVersion                          *int64
	GraphJSON, OnRestart                    string
	CheckpointJSON                         []string
}

func inspectSelectedReleaseWorkflows(ctx context.Context, reader rowsQueryer, check func(SelectedReleaseWorkflow) error) error {
	rows, err := reader.QueryContext(ctx, `SELECT r.id,r.workspace_id,r.workflow_id,r.status,r.workflow_version,
		CASE WHEN r.workflow_version IS NULL THEN w.graph_json ELSE v.graph_json END,
		CASE WHEN r.workflow_version IS NULL THEN w.on_restart ELSE v.on_restart END,
		(SELECT json_group_array(checkpoint_json) FROM (
			SELECT checkpoint_json FROM workflow_checkpoints WHERE run_id=r.id ORDER BY node_id
		))
		FROM workflow_runs r
		LEFT JOIN workflows w ON w.id=r.workflow_id AND w.workspace_id=r.workspace_id
		LEFT JOIN workflow_versions v ON v.workflow_id=w.id AND v.version=r.workflow_version
		WHERE r.status IN ('pending','running') ORDER BY r.started_at,r.id`)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSelectedReleaseWorkflowUnresolved, err)
	}
	defer rows.Close()
	for rows.Next() {
		var definition SelectedReleaseWorkflow
		var graph, restart sql.NullString
		var checkpoints string
		if err := rows.Scan(&definition.RunID, &definition.WorkspaceID, &definition.WorkflowID,
			&definition.Status, &definition.PinnedVersion, &graph, &restart, &checkpoints); err != nil {
			return fmt.Errorf("%w: %w", ErrSelectedReleaseWorkflowUnresolved, err)
		}
		if !graph.Valid || !restart.Valid ||
			(restart.String != "resume" && restart.String != "fail") {
			return ErrSelectedReleaseWorkflowUnresolved
		}
		definition.GraphJSON, definition.OnRestart = graph.String, restart.String
		if err := json.Unmarshal([]byte(checkpoints), &definition.CheckpointJSON); err != nil {
			return fmt.Errorf("%w: unreadable workflow checkpoints", ErrSelectedReleaseWorkflowUnresolved)
		}
		if err := check(definition); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrSelectedReleaseWorkflowUnresolved, err)
	}
	return nil
}
