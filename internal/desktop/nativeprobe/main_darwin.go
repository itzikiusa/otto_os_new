//go:build darwin && cgo

// nativeprobe is an isolated AppKit capability experiment, not the Otto shell.
// It never reads Otto state, contacts a daemon, or installs a Wails bridge.
package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
int otto_native_probe(void);
*/
import "C"

import (
	"os"
	"runtime"
)

func init() { runtime.LockOSThread() }

func main() { os.Exit(int(C.otto_native_probe())) }
