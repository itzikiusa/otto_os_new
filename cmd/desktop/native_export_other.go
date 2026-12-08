//go:build !darwin || !cgo

package main

import (
	"context"
	"errors"
)

func nativeExportRunActual(ctx context.Context, request, assets []byte) (int, error) {
	return 1, errors.New("native continuity export requires installed macOS WebKit")
}
