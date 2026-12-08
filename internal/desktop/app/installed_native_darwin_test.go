//go:build darwin && cgo

package app

import "testing"

// Constructor-only: no AppKit loop, registration, launchctl or installation.
func TestInstalledNativeConstructorSupportedIsInert(t *testing.T) {
	shell, err := NewInstalledNativeShell()
	if err != nil || shell == nil {
		t.Fatal(shell, err)
	}
	concrete, ok := shell.(*installedNativeShell)
	if !ok || concrete.run == nil {
		t.Fatal("missing shared native runner")
	}
}
