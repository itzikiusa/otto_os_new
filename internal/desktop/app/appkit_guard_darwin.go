//go:build darwin && cgo

package app

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo otto_appkit_guard_probe CFLAGS: -DOTTO_APPKIT_GUARD_PROBE
#include <stdint.h>
int otto_appkit_guard_install(void);
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"otto/internal/desktop/panicguard"
	"sync/atomic"
)

var desktopCrashLog atomic.Pointer[panicguard.Logger]

func nativeCrashLogger() *panicguard.Logger { return desktopCrashLog.Load() }

func prepareNativeCrashGuards(version string) error {
	home, homeErr := os.UserHomeDir()
	path := desktopCrashLogPath(home, homeErr, func() (string, error) {
		account, err := user.Current()
		if err != nil {
			return "", err
		}
		return account.HomeDir, nil
	})
	desktopCrashLog.Store(newDesktopCrashLogger(path, version))
	if C.otto_appkit_guard_install() == 0 {
		return errors.New("native crash guards require the AppKit main thread")
	}
	return nil
}

//export ottoAppKitLogException
func ottoAppKitLogException(what *C.char, detail *C.char, count C.uint64_t) {
	if logger := desktopCrashLog.Load(); logger != nil {
		logger.Append(fmt.Sprintf("=== contained: Objective-C exception in %s (#%d, event dropped)\n%s\n\n", C.GoString(what), uint64(count), C.GoString(detail)))
	}
}
