package dbviewer

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/sqlaccess"
	"time"
)

func (s *Service) GuardExport(ctx context.Context, id, user, statement string, node *string) error {
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return e
	}
	return s.guardExportSnapshot(ctx, snap, user, statement, node)
}
func (s *Service) guardExportSnapshot(ctx context.Context, snap accessSnapshot, user, statement string, node *string) error {
	request := model.QueryRequest{Statement: statement, Node: node}
	if e := s.authorizeSnapshot(ctx, snap, user, node, "db_export"); e != nil {
		return e
	}
	engine, ok := engineForKind(snap.connection.Kind)
	if !ok {
		return core.Error{Kind: core.Invalid, Detail: "not a database"}
	}
	if e := EnsureExportReadOnly(ctx, s.parser, engine, statement); e != nil {
		return e
	}
	if snap.policy.Mode == access.Enforced {
		operations, e := sqlaccess.Operations(ctx, s.parser, engine, statement, func(engine model.Engine, sql string) bool { return StatementIsWrite(ctx, s.parser, engine, sql) })
		if e != nil {
			return e
		}
		if len(operations) != 1 || operations[0] != "db_query" {
			return core.Error{Kind: core.Forbidden, Detail: "exports must contain only read queries"}
		}
	}
	if e := s.executionAccessSnapshot(ctx, snap, user, request); e != nil {
		return e
	}
	return guardWrite(ctx, s.parser, snap.connection, request)
}
func (s *Service) exportEligible(ctx context.Context, id, user, statement string, node *string, r *resolved) error {
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return e
	}
	if e = s.guardExportSnapshot(ctx, snap, user, statement, node); e != nil {
		return e
	}
	return s.checkResolvedScopeSnapshot(ctx, snap, user, node, "db_export", r)
}
func (s *Service) monitorExport(ctx context.Context, id, user, statement string, node *string, r *resolved, execute func(context.Context, model.Config) (model.ExportCounts, error)) (model.ExportCounts, error) {
	// Own a separate tunnel/config snapshot until the native operation exits,
	// including when scope revocation stops its observer first.
	held := r.clone()
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct {
		counts model.ExportCounts
		err    error
	}, 1)
	go func() {
		defer held.release()
		counts, e := model.RunWithLifecycle(run, held.config, func(native context.Context) (model.ExportCounts, error) { return execute(native, held.config) })
		done <- struct {
			counts model.ExportCounts
			err    error
		}{counts, e}
	}()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return model.ExportCounts{}, ctx.Err()
		case output := <-done:
			if e := s.exportEligible(ctx, id, user, statement, node, r); e != nil {
				return model.ExportCounts{}, e
			}
			return output.counts, output.err
		case <-timer.C:
			if e := s.exportEligible(ctx, id, user, statement, node, r); e != nil {
				return model.ExportCounts{}, e
			}
			timer.Reset(s.eligibilityTick)
		}
	}
}
func (s *Service) export(ctx context.Context, id, user, statement string, node *string, execute func(context.Context, *resolved, *string) (model.ExportCounts, error)) (model.ExportCounts, uint64, error) {
	owned, release, e := s.AdmitOperation(ctx)
	if e != nil {
		return model.ExportCounts{}, 0, e
	}
	defer release()
	ctx = owned
	node = canonicalNode(node)
	if e := s.GuardExport(ctx, id, user, statement, node); e != nil {
		return model.ExportCounts{}, 0, e
	}
	r, e := s.resolve(ctx, id, user, accessChild(node), "db_export", false)
	if e != nil {
		return model.ExportCounts{}, 0, e
	}
	defer r.release()
	r.config.Params["__read_only_execution"] = json.RawMessage(`true`)
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return model.ExportCounts{}, 0, e
	}
	if e = s.access.verifyNative(ctx, snap.connection, snap.policy, user, r.profileID, r.driver, r.config); e != nil {
		return model.ExportCounts{}, 0, e
	}
	started := time.Now()
	counts, e := execute(ctx, r, node)
	elapsed := uint64(time.Since(started).Milliseconds())
	var failure *string
	rows := int64(counts.Rows)
	if e != nil {
		message := e.Error()
		failure = &message
		rows = 0
	}
	_ = s.repository.AddHistory(ctx, id, user, statement, e == nil, int64(elapsed), rows, failure)
	return counts, elapsed, e
}
func (s *Service) ExportToWriter(ctx context.Context, id, user, statement string, node *string, format model.ExportFormat, maxRows *uint64, writer model.ExportWriter) (model.ExportCounts, uint64, error) {
	return s.export(ctx, id, user, statement, node, func(run context.Context, r *resolved, node *string) (model.ExportCounts, error) {
		return s.monitorExport(run, id, user, statement, node, r, func(native context.Context, cfg model.Config) (model.ExportCounts, error) {
			return r.driver.ExportToWriter(native, cfg, statement, node, format, maxRows, writer)
		})
	})
}
func (s *Service) ExportToPath(ctx context.Context, id, user, statement string, node *string, format model.ExportFormat, maxRows *uint64, path string) (model.ExportCounts, uint64, error) {
	owned, release, e := s.AdmitOperation(ctx)
	if e != nil {
		return model.ExportCounts{}, 0, e
	}
	defer release()
	ctx = owned
	c, e := s.connections.Get(ctx, id)
	if e != nil {
		return model.ExportCounts{}, 0, e
	}
	if e = s.access.requireLocalPathUser(ctx, c, user); e != nil {
		return model.ExportCounts{}, 0, e
	}
	return s.export(ctx, id, user, statement, node, func(run context.Context, r *resolved, node *string) (model.ExportCounts, error) {
		return s.monitorExport(run, id, user, statement, node, r, func(native context.Context, cfg model.Config) (model.ExportCounts, error) {
			return r.driver.ExportToPath(native, cfg, statement, node, format, maxRows, path)
		})
	})
}
