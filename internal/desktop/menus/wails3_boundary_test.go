package menus

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"testing"
)

// Compilation must prove the real shared native builder returns a v3 tree.
// A host-local duplicate builder does not satisfy the shared-package boundary.
func TestSharedNativeMenuUsesWails3Tree(t *testing.T) {
	var build func(func(string)) (*application.Menu, error) = Build
	if _, err := build(nil); err == nil {
		t.Fatal("native menu accepted absent host dispatcher")
	}
}
