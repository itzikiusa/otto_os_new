//go:build !connectors_redis_only

package daemon

import (
	"context"
	"errors"

	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/mongodb"
	"otto/internal/dbdrivers/mysql"
	"otto/internal/dbdrivers/postgres"
	"otto/internal/dbviewer"
	"otto/internal/sqlast"
	"otto/internal/state"
)

func composeDatabaseRegistry(parent context.Context, store *state.Store, syntax sqlast.Parser, options BootOptions) (*dbviewer.Registry, func() error, error) {
	my, err := mysql.New(syntax)
	if err != nil {
		return nil, nil, err
	}
	pg, err := postgres.New(syntax)
	if err != nil {
		return nil, nil, err
	}
	red, workerClose, err := composeRedisDriver(options)
	if err != nil {
		return nil, nil, err
	}
	spool, err := ownedStateScratchDirectory(parent, store, "clickhouse-native-files", "ClickHouse Native file")
	if err != nil {
		return nil, nil, err
	}
	fileOptions := clickhouse.NativeFileTransferOptions{SpoolDirectory: spool, Limits: databaseNativeFileLimits(options)}
	var ch *clickhouse.Driver
	if options.NativeCLITransfers == nil {
		ch, err = clickhouse.NewWithNativeFiles(syntax, fileOptions)
	} else {
		cliOptions := *options.NativeCLITransfers
		cliOptions.SpoolDirectory, err = ownedStateScratchDirectory(parent, store, "clickhouse-native-client", "ClickHouse native format client")
		if err != nil {
			return nil, nil, err
		}
		ch, err = clickhouse.NewWithTransfers(syntax, fileOptions, cliOptions)
	}
	if err != nil {
		return nil, nil, err
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		if workerClose != nil {
			_ = workerClose()
		}
		return nil, nil, err
	}
	mongoBase := mongodb.New(syntax)
	mongo, mongoWorkerClose, err := wrapMongoReadWorker(dir, mongoBase, options)
	if err != nil {
		if workerClose != nil {
			_ = workerClose()
		}
		return nil, nil, err
	}
	redisWorkerClose := workerClose
	var combinedClose func() error
	if redisWorkerClose != nil || mongoWorkerClose != nil {
		combinedClose = func() error {
			var closeErr error
			if redisWorkerClose != nil {
				closeErr = errors.Join(closeErr, redisWorkerClose())
			}
			if mongoWorkerClose != nil {
				closeErr = errors.Join(closeErr, mongoWorkerClose())
			}
			return closeErr
		}
	}
	reg, err := dbviewer.NewRegistry(my, pg, red, ch, mongo)
	if err != nil {
		if combinedClose != nil {
			_ = combinedClose()
		}
		return nil, nil, err
	}
	return reg, combinedClose, nil
}
