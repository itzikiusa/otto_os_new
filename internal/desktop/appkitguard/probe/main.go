//go:build darwin && cgo && otto_appkit_guard_probe

package main

import (
	"os"
	"otto/internal/desktop/app"
	"runtime"
)

func init() { runtime.LockOSThread() }
func main() {
	if len(os.Args) != 2 {
		os.Exit(2)
	}
	os.Exit(app.RunNativeCrashGuardProbe(os.Args[1]))
}
