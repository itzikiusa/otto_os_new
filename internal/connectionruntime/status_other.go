//go:build !(darwin || linux || freebsd || openbsd || netbsd || dragonfly)

package connectionruntime

import "os"

func processSignal(_ *os.ProcessState) string { return "" }
