//go:build darwin && cgo && otto_desktop_probe && otto_desktop_roles_probe && otto_desktop_bar_probe && otto_desktop_snips_probe

package app

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks -DOTTO_DESKTOP_SNIPS_PROBE
#cgo LDFLAGS: -framework Cocoa -framework WebKit
*/
import "C"
import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Test-binary preflight runs before any native startup/default registration.
// Read the ACTUAL CLI profile; no ambient source/installed path is discovered.
func init() {
	profile := ""
	for i, arg := range os.Args[1:] {
		if strings.HasPrefix(arg, "--data-dir=") {
			profile = strings.TrimPrefix(arg, "--data-dir=")
		}
		if strings.HasPrefix(arg, "-data-dir=") {
			profile = strings.TrimPrefix(arg, "-data-dir=")
		}
		if (arg == "--data-dir" || arg == "-data-dir") && i+2 < len(os.Args) {
			profile = os.Args[i+2]
		}
	}
	if !filepath.IsAbs(profile) {
		panic("Snip application probe requires an absolute explicit --data-dir")
	}
	if err := validateSnipProbeShortcuts(profile); err != nil {
		panic(err)
	}
	isolated := strings.TrimSpace(os.Getenv("OTTO_E2E"))
	if isolated != "1" && !strings.EqualFold(isolated, "true") {
		panic("Snip application probe requires OTTO_E2E=1 to avoid the actual pasteboard")
	}
	fmt.Println("PASS actual-app-snip-private-disabled-shortcuts-and-clipboard-preflight")
}
