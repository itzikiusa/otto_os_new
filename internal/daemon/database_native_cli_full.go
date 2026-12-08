//go:build !connectors_redis_only

package daemon

import (
	"context"

	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/rawtransfer"
	"otto/internal/state"
)

func databaseNativeCLIOptions(ctx context.Context, store *state.Store, selected nativeCLISelection, options BootOptions) (*rawtransfer.NativeCLITransferOptions, error) {
	return databaseNativeCLISelection(ctx, store, selected, options, clickhouse.NativeCLIOptionsForSelectedArtifact)
}
