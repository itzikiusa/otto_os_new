//go:build !otto_go_memdiag

package daemon

import "context"

func startGoMemoryDiagnostic(_ context.Context, _ string, _ *usageRuntime) (func() error, error) {
	return func() error { return nil }, nil
}
