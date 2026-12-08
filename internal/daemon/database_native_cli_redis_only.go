//go:build connectors_redis_only

package daemon

import (
	"context"

	"otto/internal/dbdrivers/rawtransfer"
	"otto/internal/state"
)

func databaseNativeCLIOptions(_ context.Context, _ *state.Store, _ nativeCLISelection, _ BootOptions) (*rawtransfer.NativeCLITransferOptions, error) {
	return nil, nil
}
