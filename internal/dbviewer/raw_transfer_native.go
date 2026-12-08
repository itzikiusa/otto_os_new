//go:build !connectors_redis_only

package dbviewer

import (
	"context"

	"otto/internal/core"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/rawtransfer"
)

func (s *Service) NativeImportBlocks(ctx context.Context, id, user string, request clickhouse.NativeImportRequest, producer clickhouse.NativeProducer, confirm bool) (clickhouse.RawResult, error) {
	if producer == nil {
		return clickhouse.RawResult{}, core.Error{Kind: core.Invalid, Detail: "native block producer is required"}
	}
	database, node, e := transferDatabase(request.Database)
	if e != nil {
		return clickhouse.RawResult{}, e
	}
	request.Database = database
	request.QueryID = core.NewID()
	request.Settings = copyTransferSettings(request.Settings)
	return s.runRawTransfer(ctx, id, user, rawImportStatement(database, request.Table), node, true, confirm, func(run context.Context, driver rawtransfer.Driver, cfg model.Config) (rawtransfer.RawResult, error) {
		native, ok := driver.(clickhouse.TransferDriver)
		if !ok {
			return rawtransfer.RawResult{}, core.Error{Kind: core.Invalid, Detail: "ClickHouse native block transport is unavailable"}
		}
		return native.NativeImportBlocks(run, cfg, request, producer)
	})
}

func (s *Service) NativeExportBlocks(ctx context.Context, id, user string, request clickhouse.NativeExportRequest, consumer clickhouse.NativeConsumer) (clickhouse.RawResult, error) {
	if consumer == nil {
		return clickhouse.RawResult{}, core.Error{Kind: core.Invalid, Detail: "native block consumer is required"}
	}
	database, node, e := transferDatabase(request.Database)
	if e != nil {
		return clickhouse.RawResult{}, e
	}
	request.Database = database
	request.QueryID = core.NewID()
	request.Settings = copyTransferSettings(request.Settings)
	return s.runRawTransfer(ctx, id, user, request.Statement, node, false, false, func(run context.Context, driver rawtransfer.Driver, cfg model.Config) (rawtransfer.RawResult, error) {
		native, ok := driver.(clickhouse.TransferDriver)
		if !ok {
			return rawtransfer.RawResult{}, core.Error{Kind: core.Invalid, Detail: "ClickHouse native block transport is unavailable"}
		}
		return native.NativeExportBlocks(run, cfg, request, consumer)
	})
}
