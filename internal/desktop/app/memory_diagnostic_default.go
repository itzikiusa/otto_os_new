//go:build !otto_go_memdiag

package app

import "context"

func startGoMemoryDiagnostic(_ context.Context, _ string) (func() error, error) {
	return func() error { return nil }, nil
}
