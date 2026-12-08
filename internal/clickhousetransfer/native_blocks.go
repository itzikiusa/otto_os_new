//go:build !connectors_redis_only

package clickhousetransfer

import (
	"context"

	"otto/internal/dbdrivers/clickhouse"
)

func (s *Service) ImportBlocks(ctx context.Context, connection, user string, req clickhouse.NativeImportRequest, source clickhouse.NativeProducer, confirm bool) (clickhouse.RawResult, error) {
	run, done, e := s.begin(ctx)
	if e != nil {
		return clickhouse.RawResult{}, e
	}
	defer done()
	return s.db.NativeImportBlocks(run, connection, user, req, source, confirm)
}

func (s *Service) ExportBlocks(ctx context.Context, connection, user string, req clickhouse.NativeExportRequest, sink clickhouse.NativeConsumer) (clickhouse.RawResult, error) {
	run, done, e := s.begin(ctx)
	if e != nil {
		return clickhouse.RawResult{}, e
	}
	defer done()
	return s.db.NativeExportBlocks(run, connection, user, req, sink)
}
