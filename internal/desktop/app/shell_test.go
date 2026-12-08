package app

import (
	"context"
	"errors"
	"testing"

	"otto/internal/desktop/nativebridge"
)

func TestNativeShellCannotStartAfterOwnerCancellation(t *testing.T) {
	shell, err := NewNativeShell()
	if err != nil {
		if !errors.Is(err, nativebridge.ErrPlatform) {
			t.Fatal(err)
		}
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err = shell.Run(ctx, Boot{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled owner entered native startup: %v", err)
	}
}
