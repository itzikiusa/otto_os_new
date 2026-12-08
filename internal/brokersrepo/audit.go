package brokersrepo

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
)

type BrokerAuditRow struct{ ID, ClusterID, UserID, Operation, Detail, PerformedAt string }

// AuditRepo is append-only; mutation/deletion methods are intentionally absent.
type AuditRepo struct{ pool *state.Store }
type BrokerAuditRepo = AuditRepo

func NewAudit(s *state.Store) *AuditRepo { return &AuditRepo{pool: s} }
func (r *AuditRepo) Record(ctx context.Context, cluster, user, operation string, detail any) error {
	text, e := jsonText(detail)
	if e != nil {
		return e
	}
	_, e = r.pool.Writer.ExecContext(ctx, "INSERT INTO broker_write_audit (id, cluster_id, user_id, operation, detail, performed_at) VALUES (?, ?, ?, ?, ?, ?)", core.NewID(), cluster, user, operation, text, chronotime.Now().RFC3339())
	return dbError("broker audit insert", e)
}
