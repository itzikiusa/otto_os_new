//go:build !darwin || !cgo

package app

import (
	"errors"
	"otto/internal/desktop/nativebridge"
	"testing"
)

func TestInstalledNativeConstructorUnsupportedParity(t *testing.T) {
	s, e := NewInstalledNativeShell()
	if s != nil || !errors.Is(e, nativebridge.ErrPlatform) {
		t.Fatal(s, e)
	}
}
