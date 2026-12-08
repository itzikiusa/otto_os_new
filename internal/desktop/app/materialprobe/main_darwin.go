//go:build darwin && cgo && otto_material_probe

// Root-only native qualification of the adjacent production preparation hook.
// Creates unshown private AppKit objects; never starts a daemon or loads a URL.
package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
int otto_primary_material_probe(void);
*/
import "C"

import (
	"encoding/json"
	"os"
	"runtime"
)

func main() {
	runtime.LockOSThread()
	mask := int(C.otto_primary_material_probe())
	labels := []string{
		"existing-wails-material-reused", "source-material-state-preserved",
		"repeat-preparation-idempotent", "missing-material-created-once",
		"original-webview-retained", "invalid-view-rejected",
		"full-content-material-frame", "webview-script-authority-unchanged",
	}
	checks := make(map[string]bool, len(labels))
	for i, label := range labels {
		checks[label] = mask&(1<<i) != 0
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
		"passed": mask == 255, "checks": checks,
		"scope": "private unshown native objects; not a memory benchmark",
	})
	if mask != 255 {
		os.Exit(1)
	}
}
