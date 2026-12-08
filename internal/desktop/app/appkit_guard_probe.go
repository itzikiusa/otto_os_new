//go:build darwin && cgo && otto_appkit_guard_probe

package app

/*
int otto_appkit_guard_probe(void);
*/
import "C"

import (
	"fmt"
	"io"
	"os"
	"otto/internal/desktop/panicguard"
	"path/filepath"
	"strings"
)

// RunNativeCrashGuardProbe exists only in a root-owned optional executable.
// It mutates runtime methods in that owned process, never another application.
func RunNativeCrashGuardProbe(path string) int {
	if !filepath.IsAbs(path) {
		return 2
	}
	if _, e := os.Lstat(path); !os.IsNotExist(e) {
		return 2
	}
	desktopCrashLog.Store(panicguard.New(panicguard.Options{Path: path, Version: "private-native-fixture", Stderr: io.Discard}))
	failures := int(C.otto_appkit_guard_probe())
	raw, e := os.ReadFile(path)
	if e != nil || !strings.Contains(string(raw), "Objective-C exception in test (#1, event dropped)") || strings.Count(string(raw), "Objective-C exception in test (") != 21 {
		fmt.Println("FAIL appkit-owned-exception-log")
		failures++
	} else {
		fmt.Println("PASS appkit-owned-exception-log")
	}
	fmt.Printf("RESULT native-crashguard failures=%d\n", failures)
	return failures
}
