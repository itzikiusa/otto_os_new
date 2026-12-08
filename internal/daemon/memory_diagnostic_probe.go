//go:build otto_go_memdiag

package daemon

import (
	"context"
	"otto/internal/gomemdiag"
)

func startGoMemoryDiagnostic(ctx context.Context, dataDir string, borrowed *usageRuntime) (func() error, error) {
	extra := func(queryCtx context.Context) gomemdiag.Extra {
		if borrowed == nil || borrowed.engine == nil {
			return gomemdiag.Extra{Status: "unavailable"}
		}
		client := borrowed.engine.ClickHouse()
		if client == nil {
			return gomemdiag.Extra{Status: "unavailable"}
		}
		return gomemdiag.ReadClickHouse(queryCtx, client)
	}
	owner, err := gomemdiag.StartIfEnabled(ctx, "daemon", dataDir, extra)
	if err != nil {
		return nil, err
	}
	return owner.Close, nil
}
