package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
)

// InsertRun joins a caller-owned transaction on the selected migrated state.
// It performs the same insertion as CreateRun; it neither commits nor admits
// execution. The host must commit its correlated handoff before scheduling it.
func InsertRun(ctx context.Context, tx *sql.Tx, workflow, workspace string, input json.RawMessage, creator *string) (WorkflowRun, error) {
	return insertRun(ctx, tx, workflow, workspace, input, creator)
}

// CancelInTransaction performs the existing single-winner cancellation CAS.
// It emits no wakeup. After successful commit and a nonnil revision, the host
// must call Store.AnnounceCancel on the Store belonging to that transaction.
func CancelInTransaction(ctx context.Context, tx *sql.Tx, id string) (*int64, error) {
	return cancelInTransaction(ctx, tx, id)
}

// AnnounceCancel is the explicit postcommit wakeup for a host-owned transaction.
// Durable SQLite state remains authority; notices never decide cancellation.
func (s *Store) AnnounceCancel(id string) {
	announceCancel(s.db, id)
	announceCompletion(s.db, id)
}
