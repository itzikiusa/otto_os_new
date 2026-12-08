//go:build connectors_redis_only

package daemon

import (
	"context"

	"otto/internal/dbviewer"
	"otto/internal/sqlast"
	"otto/internal/state"
)

func composeDatabaseRegistry(_ context.Context, _ *state.Store, _ sqlast.Parser, options BootOptions) (*dbviewer.Registry, func() error, error) {
	red, workerClose, err := composeRedisDriver(options)
	if err != nil {
		return nil, nil, err
	}
	reg, err := dbviewer.NewEditionRegistry(red)
	if err != nil {
		if workerClose != nil {
			_ = workerClose()
		}
		return nil, nil, err
	}
	return reg, workerClose, nil
}
